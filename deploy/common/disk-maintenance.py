#!/usr/bin/env python3
"""Daily disk maintenance for a Linux host running AgentWorks (PLAT-746-799). Runs as root.

1. Remove whole chat runtime folders (cli-runtimes/v1/<digest>, in the app's state and in each slot's
   state) unused for RUNTIME_IDLE_DAYS, and deleted chats' folders (the server renames them to
   .deleted-<digest>-<time> when the chat is deleted) at once (GitHub #7108). A chat that comes back
   after that starts a fresh native session from its saved history, which lives elsewhere.
   In the remaining chat folders (.sandbox-cache) unused for IDLE_DAYS: remove download caches and
   temp files. Chat history, session databases, settings, homes and logins stay there.
2. Remove a slot's shared tool-cache when it is over TOOL_CACHE_CAP_GB and unused.
3. Remove regenerable temp caches: node compile cache files and leftover go-build temp folders
   in /tmp, and root's Go build cache files, once unused for TEMP_CACHE_DAYS.
4. Log the biggest slot accounts with their user id (from slots.json), so growth maps to a person.
5. Save folder sizes, log what grew, and warn below LOW_FREE_PERCENT free.
(Build and verify caches have their own caps in build-release.sh and verify-change.sh.)

Nothing a live process points at is removed. Without --apply it only reports.
"""
import argparse, glob, json, os, re, shutil, stat, subprocess, time

IDLE_DAYS = 7
RUNTIME_IDLE_DAYS = 30  # a chat runtime folder unused this long goes whole (#7108)
RUNTIME_NAME = re.compile(r'[0-9a-f]{64}|\.deleted-[0-9a-f]{64}-[0-9]+')  # a chat's, or a deleted chat's
TOOL_CACHE_CAP_GB = 10
LOW_FREE_PERCENT = 15
KEEP_REPORTS = 60
TEMP_CACHE_DAYS = 2  # node compile cache and leftover go-build temp folders are rebuilt on demand
ROOT_GOCACHE_DAYS = 3
# Allowlist inside a chat home's .cache. Anything else (browser profiles, tokens) stays.
CHAT_CACHES = ('pip', 'uv', 'chroma', 'huggingface/hub', 'huggingface/xet', 'hyperframes', 'node',
               'ms-playwright/chromium-*', 'ms-playwright/chromium_headless_shell-*', 'ms-playwright/ffmpeg-*',
               'ms-playwright/firefox-*', 'ms-playwright/webkit-*', 'camoufox/browsers', 'camoufox/fonts',
               'camoufox/browser', 'camoufox/addons', 'camoufox/libxul.so', 'camoufox/omni.ja', 'camoufox/*.mmdb')


def log(event, **values):
    print('[DISK_MAINTENANCE] event=%s %s' % (event, ' '.join('%s=%s' % kv for kv in values.items())), flush=True)


def size(p, newest=None):
    try: st = os.lstat(p)
    except OSError: return 0
    t = st.st_blocks*512
    if stat.S_ISDIR(st.st_mode):
        s = [p]
        while s:
            try:
                with os.scandir(s.pop()) as it:
                    for e in it:
                        x = e.stat(follow_symlinks=False); t += x.st_blocks*512
                        if stat.S_ISDIR(x.st_mode): s.append(e.path)
            except OSError: pass
    return t
def newest(top):
    n = 0; s = [top]
    while s:
        try:
            with os.scandir(s.pop()) as it:
                for e in it:
                    x = e.stat(follow_symlinks=False)
                    if stat.S_ISDIR(x.st_mode): s.append(e.path)
                    else: n = max(n, x.st_mtime)
        except OSError: pass
    return n
def refs():  # paths any live process points at (held in memory only, never printed)
    out = set(); pat = re.compile(rb'/srv/[^\0\n :="\']+')
    for pid in os.listdir('/proc'):
        if not pid.isdigit() or int(pid) == os.getpid(): continue
        b = '/proc/' + pid
        for l in [b+'/cwd', b+'/exe'] + glob.glob(b+'/fd/*'):
            try: out.add(os.readlink(l))
            except OSError: pass
        for f in ('maps', 'cmdline', 'environ'):
            try: out.update(m.decode('utf-8','replace') for m in pat.findall(open(b+'/'+f,'rb').read()))
            except OSError: pass
    return out
def rm(p, apply):
    if os.path.islink(p) or os.path.realpath(p) != p: return 0
    z = size(p)
    if apply:
        if os.path.isdir(p): shutil.rmtree(p, ignore_errors=True)
        else:
            try: os.remove(p)
            except OSError: pass
        z -= size(p)
    return z

def used(path, live):
    return any(r == path or r.startswith(path + '/') for r in live)


def sandbox_caches(root):
    found, stack = [], [root]
    while stack:
        try:
            with os.scandir(stack.pop()) as entries:
                for e in entries:
                    if e.is_dir(follow_symlinks=False):
                        (found if e.name == '.sandbox-cache' else stack).append(e.path)
        except OSError:
            pass
    return found


def chat_items(cache):
    items = []
    for home in glob.glob(glob.escape(cache) + '/cli-home/*'):
        for pattern in CHAT_CACHES:
            items += glob.glob(glob.escape(home) + '/.cache/' + pattern)
        tmp = home + '/tmp'
        if os.path.isdir(tmp) and not os.path.islink(tmp):
            items += [e.path for e in os.scandir(tmp)]
    stack = [cache]
    while stack:
        try:
            with os.scandir(stack.pop()) as entries:
                for e in entries:
                    if not e.is_dir(follow_symlinks=False):
                        continue
                    if e.name in ('_cacache', '_npx'):
                        items.append(e.path)
                    else:
                        stack.append(e.path)
        except OSError:
            pass
    return items


def clean_chats(root, live, apply, now):
    freed = 0
    for cache in sandbox_caches(root):
        # Only chat runtime folders: a project's own .sandbox-cache is its working tool folder.
        if '/cli-runtimes/' not in cache or now - newest(cache) <= IDLE_DAYS * 86400:
            continue
        if used(os.path.dirname(cache), live):
            continue
        for path in chat_items(cache):
            if os.path.lexists(path):
                freed += rm(path, apply)
    log('chat_caches', applied=apply, freed_gb='%.1f' % (freed / 1e9))


def runtime_folders(root):
    """Chat runtime folders: <product>/state/cli-runtimes/v1/* (before slots) and
    <product>/slots/state/<slot>/cli-runtimes/v1/*. Only real folders named by a digest."""
    out = []
    for pattern in ('/*/state/cli-runtimes/v1', '/*/slots/state/*/cli-runtimes/v1'):
        for base in glob.glob(glob.escape(root) + pattern):
            try:
                with os.scandir(base) as entries:  # scandir, not glob: glob skips the .deleted- names
                    out += [e.path for e in entries if RUNTIME_NAME.fullmatch(e.name) and e.is_dir(follow_symlinks=False)]
            except OSError:
                pass
    return sorted(out)


def prune_runtimes(root, live, apply, now):
    """Remove deleted chats' runtime folders and whole runtime folders idle for RUNTIME_IDLE_DAYS (#7108)."""
    counts = {'deleted': 0, 'idle': 0, 'in_use': 0, 'recent': 0}
    freed = {'deleted': 0, 'idle': 0}
    for path in runtime_folders(root):
        kind = 'deleted' if os.path.basename(path).startswith('.deleted-') else 'idle'
        if used(path, live):
            counts['in_use'] += 1
            continue
        if kind == 'idle' and now - newest(path) <= RUNTIME_IDLE_DAYS * 86400:
            counts['recent'] += 1
            continue
        counts[kind] += 1
        freed[kind] += rm(path, apply)
    log('chat_runtimes', applied=apply, removed_deleted=counts['deleted'], removed_idle=counts['idle'],
        kept_in_use=counts['in_use'], kept_recent=counts['recent'], freed_deleted_gb='%.1f' % (freed['deleted'] / 1e9),
        freed_idle_gb='%.1f' % (freed['idle'] / 1e9), idle_days=RUNTIME_IDLE_DAYS)


def cap_tool_caches(root, live, apply):
    for path in glob.glob(root + '/*/slots/state/*/tool-cache'):
        total = size(path)
        if total <= TOOL_CACHE_CAP_GB * 1e9:
            continue
        if used(os.path.dirname(path), live):
            log('tool_cache_kept', path=path, gb='%.1f' % (total / 1e9), reason='in_use')
            continue
        log('tool_cache_removed', path=path, applied=apply, freed_gb='%.1f' % (rm(path, apply) / 1e9))


def clean_temp_caches(live, apply, now):
    freed = 0
    for top, days in (('/tmp/node-compile-cache', TEMP_CACHE_DAYS), ('/root/.cache/go-build', ROOT_GOCACHE_DAYS)):
        for base, dirs, files in os.walk(top):
            for name in files:
                path = os.path.join(base, name)
                try:
                    st = os.lstat(path)
                    if stat.S_ISREG(st.st_mode) and now - max(st.st_mtime, st.st_atime) > days * 86400:
                        freed += st.st_blocks * 512
                        if apply: os.remove(path)
                except OSError: pass
    for path in glob.glob('/tmp/go-build*'):  # a go build's work folder; finished builds leave it behind
        try:
            if os.path.isdir(path) and not os.path.islink(path) and now - newest(path) > TEMP_CACHE_DAYS * 86400 and not used(path, live):
                freed += rm(path, apply)
        except OSError: pass
    log('temp_caches', applied=apply, freed_gb='%.1f' % (freed / 1e9))


def slot_usage(root):
    try:
        with open('/etc/agentworks/slots.json') as table:
            slots = json.load(table).get('slots', {})
    except (OSError, ValueError, AttributeError):
        return
    rows = sorted(((size(root + '/agents/slots/home/' + s) + size(root + '/agents/slots/state/' + s), s, u)
                   for s, u in slots.items()), reverse=True)
    for total, slot, user in rows[:8]:
        if total >= 1e9:
            log('slot_usage', slot=slot, user_id=user, gb='%.1f' % (total / 1e9))


def folder_sizes():
    out = subprocess.run(['du', '-xB1', '--max-depth=6', '/'], capture_output=True, text=True, errors='replace').stdout
    sizes = {}
    for line in out.splitlines():
        value, path = line.split('\t', 1)
        if path.count('/') <= 2 or int(value) >= 200_000_000:
            sizes[path] = int(value)
    return sizes


def report(directory):
    os.makedirs(directory, mode=0o700, exist_ok=True)
    usage = os.statvfs('/')
    free, percent = usage.f_bavail * usage.f_frsize, 100 * usage.f_bavail / usage.f_blocks
    current = {'at': time.strftime('%Y-%m-%d %H:%M %Z'), 'free_bytes': free, 'folders': folder_sizes()}
    older = sorted(glob.glob(directory + '/sizes-*.json'))
    with open(directory + '/sizes-%s.json' % time.strftime('%Y%m%d-%H%M'), 'w') as out:
        json.dump(current, out)
    log('free', free_gb='%.1f' % (free / 1e9), free_percent='%.0f' % percent)
    if older:
        with open(older[-1]) as previous:
            before = json.load(previous)['folders']
        growth = sorted(((v - before.get(k, 0), k) for k, v in current['folders'].items()), reverse=True)
        for grew, path in growth[:10]:
            if grew >= 5e8:
                log('grew', gb='%.1f' % (grew / 1e9), path=json.dumps(path))
    for stale in sorted(glob.glob(directory + '/sizes-*.json'))[:-KEEP_REPORTS]:
        os.remove(stale)
    if percent < LOW_FREE_PERCENT:
        log('low_disk', free_gb='%.1f' % (free / 1e9), free_percent='%.0f' % percent)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--apply', action='store_true')
    parser.add_argument('--root', default='/srv')
    parser.add_argument('--reports', default='/var/lib/agentworks-disk')
    args = parser.parse_args()
    root = os.path.realpath(args.root)
    live = refs()
    prune_runtimes(root, live, args.apply, time.time())
    clean_chats(root, live, args.apply, time.time())
    cap_tool_caches(root, live, args.apply)
    clean_temp_caches(live, args.apply, time.time())
    slot_usage(root)
    report(args.reports)


if __name__ == '__main__':
    main()
