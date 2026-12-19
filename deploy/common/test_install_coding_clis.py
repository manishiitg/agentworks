"""Offline deployment provisioning checks using disposable fake vendor releases."""
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent
# The pinned Cursor SDK and Bun runtime, read from the installer's own list so a version bump needs no test edit.
CODING_SDKS_SOURCE = (ROOT/'../../agent_go/internal/codingsdks/coding-sdks.cjs').read_text()
CURSOR_SDK = re.search(r"package: '@cursor/sdk', version: '([^']+)'", CODING_SDKS_SOURCE).group(1)
BUN_VERSION = re.search(r"package: 'bun', version: '([^']+)'", CODING_SDKS_SOURCE).group(1)


class CodingCLIInstallTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.prefix = self.root / 'tools'
        self.home = self.root / 'home'
        self.fake = self.root / 'fake-bin'
        self.fake.mkdir()
        self.env = {**os.environ, 'PATH': f'{self.fake}:{os.environ["PATH"]}', 'CLI_FIXTURES': str(self.root)}
        payload = io.BytesIO()
        binary = b'#!/bin/sh\necho 1.2.14\n'
        with tarfile.open(fileobj=payload, mode='w:gz') as archive:
            item = tarfile.TarInfo('antigravity'); item.size = len(binary); item.mode = 0o755
            archive.addfile(item, io.BytesIO(binary))
        (self.root / 'payload').write_bytes(payload.getvalue())
        (self.root / 'manifest.json').write_text(json.dumps({
            'version': '1.2.14',
            'url': 'https://storage.googleapis.com/antigravity-public/test/cli.tar.gz',
            'sha512': hashlib.sha512(payload.getvalue()).hexdigest(),
        }))
        self.tool('uname', '#!/bin/sh\ncase "$1" in -s) echo Linux;; -m) echo x86_64;; esac\n')
        self.tool('timeout', '#!/bin/sh\nshift\nexec "$@"\n')
        self.tool('sleep', '#!/bin/sh\nexit 0\n')
        self.tool('npm', '''#!/usr/bin/env python3
import os,pathlib,sys
root=pathlib.Path(os.environ['CLI_FIXTURES']);args=sys.argv[1:]
if args==['--version']:print('10.9.4');sys.exit(0)
prefix=pathlib.Path(args[args.index('--prefix')+1]);(prefix/'bin').mkdir(parents=True,exist_ok=True)
with (root/'npm-calls').open('a') as f:f.write(' '.join(args)+'\\n')
packages={'@anthropic-ai/claude-code':'claude','@openai/codex':'codex','@earendil-works/pi-coding-agent':'pi','agent-browser':'agent-browser'}
for package,name in packages.items():
 if package+'@latest' not in args:continue
 p=prefix/'bin'/name;p.write_text('#!/bin/sh\\necho 1.2.14\\n'+('exit 47\\n' if name=='codex' and os.environ.get('FAIL_CODEX') else ''));p.chmod(0o700 if os.environ.get('PRIVATE_INSTALL') else 0o755)
sdks={'@anthropic-ai/claude-agent-sdk':('sdk.mjs','export function query() {}'), '@cursor/sdk':('dist/cjs/index.js','const sdk = { Agent: class Agent {} }; module.exports = sdk;')}
for package,(entry,source) in sdks.items():
 requested=next((a for a in args if a.startswith(package+'@')),None)
 if not requested:continue
 version=requested[len(package)+1:]
 target=prefix/'lib/node_modules'/package
 (target/entry).parent.mkdir(parents=True,exist_ok=True)
 (target/entry).write_text(source)
 (target/'package.json').write_text('{"version":"'+version+'"}')
bun_req=next((a for a in args if a.startswith('bun@')),None)
if bun_req:
 p=prefix/'bin'/'bun';p.write_text('#!/bin/sh\\necho '+bun_req[4:]+'\\n');p.chmod(0o755)
''')
        self.tool('curl', '''#!/usr/bin/env python3
import os,pathlib,sys
root=pathlib.Path(os.environ['CLI_FIXTURES']);args=sys.argv[1:];url=next(x for x in args if x.startswith('https://'))
with (root/'curl-calls').open('a') as f:f.write(url+'\\n')
if 'cursor.com' in url:
 content=b'#!/bin/sh\\nmkdir -p "$HOME/.local/bin"\\nprintf "#!/bin/sh\\\\necho 1.2.14\\\\n" > "$HOME/.local/bin/cursor-agent"\\nchmod +x "$HOME/.local/bin/cursor-agent"\\n'
elif 'dev.meta.ai' in url:
 content=b'#!/bin/sh\\nmkdir -p "$MUSE_INSTALL_DIR"\\nprintf "#!/bin/sh\\\\necho 1.2.14\\\\n" > "$MUSE_INSTALL_DIR/muse"\\nchmod +x "$MUSE_INSTALL_DIR/muse"\\n'
else:content=(root/('manifest.json' if 'manifests/' in url else 'payload')).read_bytes()
if '-o' in args:pathlib.Path(args[args.index('-o')+1]).write_bytes(content)
else:sys.stdout.buffer.write(content)
''')
        self.tool('sha512sum', '''#!/usr/bin/env python3
import hashlib,pathlib,sys
expected,path=sys.stdin.read().strip().split(None,1)
sys.exit(0 if hashlib.sha512(pathlib.Path(path).read_bytes()).hexdigest()==expected else 1)
''')

    def tool(self, name, source):
        path = self.fake / name; path.write_text(source); path.chmod(0o755)

    def run_installer(self, mode='auto', refresh='0'):
        return subprocess.run(['bash', str(ROOT/'install-coding-clis.sh'), str(self.prefix), str(self.home), mode, refresh],
                              env=self.env, capture_output=True, text=True, timeout=30)

    def test_unchanged_deploy_calls_no_installers_and_force_refresh_does(self):
        for _ in range(2):
            result = self.run_installer()
            self.assertEqual(result.returncode, 0, result.stderr)
        for name in ('claude', 'codex', 'cursor-agent', 'pi', 'muse', 'agy'):
            self.assertTrue((self.prefix/'bin'/name).is_file(), name)
        calls = (self.root/'npm-calls').read_text().splitlines()
        for package in ('@anthropic-ai/claude-code@latest', '@openai/codex@latest', '@earendil-works/pi-coding-agent@latest', 'agent-browser@latest', '@anthropic-ai/claude-agent-sdk@0.3.353', f'@cursor/sdk@{CURSOR_SDK}', f'bun@{BUN_VERSION}'):
            self.assertEqual(sum(package in call for call in calls), 1)
        self.assertTrue((self.prefix/'bin/bun').is_file())
        self.assertEqual((self.root/'curl-calls').read_text().count('https://cursor.com/install'), 1)
        self.assertFalse((self.home/'.gemini/antigravity-cli/settings.json').exists())
        receipt = self.prefix/'.coding-cli-state/claude.json'
        recorded = json.loads(receipt.read_text())
        recorded['recorded_at'] -= 15 * 24 * 3600
        receipt.write_text(json.dumps(recorded))
        result = self.run_installer()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('DEPLOY_REFRESH_TOOLS=1', result.stderr)
        self.assertEqual(json.loads(receipt.read_text())['recorded_at'], recorded['recorded_at'])
        self.assertEqual((self.root/'npm-calls').read_text().splitlines(), calls)
        result = self.run_installer(refresh='1')
        self.assertEqual(result.returncode, 0, result.stderr)
        refreshed = (self.root/'npm-calls').read_text().splitlines()[len(calls):]
        self.assertCountEqual(refreshed, calls)
        self.assertEqual((self.root/'curl-calls').read_text().count('https://cursor.com/install'), 2)

    def test_missing_broken_or_policy_changed_tool_repairs_only_that_tool(self):
        self.assertEqual(self.run_installer().returncode, 0)
        before = len((self.root/'npm-calls').read_text().splitlines())
        (self.prefix/'bin/pi').unlink()
        broken = self.prefix/'bin/codex'
        broken.write_text('#!/bin/sh\nexit 47\n')
        receipt = self.prefix/'.coding-cli-state/muse.json'
        receipt.write_text('{"schema":0}')
        result = self.run_installer()
        self.assertEqual(result.returncode, 0, result.stderr)
        calls = (self.root/'npm-calls').read_text().splitlines()[before:]
        self.assertEqual(len(calls), 2)
        self.assertTrue(any('@openai/codex@latest' in call for call in calls))
        self.assertTrue(any('@earendil-works/pi-coding-agent@latest' in call for call in calls))
        urls = (self.root/'curl-calls').read_text().splitlines()
        self.assertEqual(sum('dev.meta.ai' in url for url in urls), 2)
        self.assertEqual(sum('cursor.com' in url for url in urls), 1)

    def test_runtime_reuses_managed_sdks_without_a_global_npm_root(self):
        self.assertEqual(self.run_installer().returncode, 0)
        before = (self.root/'npm-calls').read_text()
        installer = ROOT.parents[1]/'agent_go/internal/codingsdks/coding-sdks.cjs'
        env = {**self.env, 'PATH': f'{self.prefix}/bin:{self.env["PATH"]}'}
        for provider, variable in [('claude-code', 'CLAUDE_AGENT_SDK_PATH'), ('cursor-cli', 'CURSOR_SDK_PATH')]:
            result = subprocess.run(['node', str(installer), '--prefix', str(self.root/'app-state'), '--provider', provider,
                                     '--prefer-global', '--check-only'], env=env, capture_output=True, text=True, timeout=30)
            self.assertEqual(result.returncode, 0, result.stderr + result.stdout)
            self.assertTrue(json.loads(result.stdout)['entries'][variable].startswith(str(self.prefix/'lib/node_modules')))
        self.assertEqual((self.root/'npm-calls').read_text(), before)

    def test_missing_sdk_export_repairs_that_sdk_before_native_default_launch(self):
        # PLAT-872-55/60: bundled CJS exports through default on import; a missing export still needs repair.
        self.assertEqual(self.run_installer().returncode, 0)
        before = len((self.root/'npm-calls').read_text().splitlines())
        entry = self.prefix/'lib/node_modules/@cursor/sdk/dist/cjs/index.js'
        entry.write_text('exports.unrelated = true;')
        result = self.run_installer()
        self.assertEqual(result.returncode, 0, result.stderr)
        calls = (self.root/'npm-calls').read_text().splitlines()[before:]
        self.assertEqual(len(calls), 1)
        self.assertIn(f'@cursor/sdk@{CURSOR_SDK}', calls[0])

    def test_wrong_sdk_version_is_repaired_and_broken_export_fails_deploy(self):
        self.assertEqual(self.run_installer().returncode, 0)
        metadata = self.prefix/'lib/node_modules/@cursor/sdk/package.json'
        metadata.write_text('{"version":"999.0.0"}')
        before = len((self.root/'npm-calls').read_text().splitlines())
        result = self.run_installer()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(len((self.root/'npm-calls').read_text().splitlines()), before + 1)
        self.assertEqual(json.loads(metadata.read_text())['version'], CURSOR_SDK)
        entry = self.prefix/'lib/node_modules/@cursor/sdk/dist/cjs/index.js'
        entry.write_text('exports.unrelated = true;')
        self.tool('npm', '#!/bin/sh\nexit 0\n')
        self.assertNotEqual(self.run_installer().returncode, 0)

    def test_existing_healthy_managed_tools_are_adopted_without_installers(self):
        self.assertEqual(self.run_installer().returncode, 0)
        import shutil
        shutil.rmtree(self.prefix/'.coding-cli-state')
        npm_before = (self.root/'npm-calls').read_text()
        curl_before = (self.root/'curl-calls').read_text()
        result = self.run_installer()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.root/'npm-calls').read_text(), npm_before)
        self.assertEqual((self.root/'curl-calls').read_text(), curl_before)

    def test_gemini_mode_preserves_other_settings_without_storing_key(self):
        settings = self.home/'.gemini/antigravity-cli/settings.json'
        settings.parent.mkdir(parents=True); settings.write_text('{"theme":"dark"}')
        result = self.run_installer('gemini')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(settings.read_text()), {'theme': 'dark', 'modelProvider': 'gemini'})
        self.assertEqual(settings.stat().st_mode & 0o777, 0o600)

    def test_bad_checksum_never_replaces_existing_agy(self):
        target = self.prefix/'bin/agy';target.parent.mkdir(parents=True);target.write_text('original')
        (self.root/'payload').write_bytes(b'corrupted download')
        result = self.run_installer()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(target.read_text(), 'original')

    def test_failed_later_step_still_opens_installed_programs_to_slots(self):
        # 2 Nov: Codex was reinstalled owner-only, a later step failed, and Codex broke for every slot.
        self.env['PRIVATE_INSTALL'] = '1'
        (self.root/'payload').write_bytes(b'corrupted download')
        self.assertNotEqual(self.run_installer().returncode, 0)
        mode = (self.prefix/'bin/codex').stat().st_mode
        self.assertEqual(mode & 0o005, 0o005, oct(mode))

    def test_published_package_without_working_binary_fails_deployment(self):
        self.env['FAIL_CODEX'] = '1'
        self.assertNotEqual(self.run_installer().returncode, 0)

    def test_installer_catalog_matches_offered_providers(self):
        catalog = (ROOT/'install-coding-clis.sh').read_text()
        binaries = re.search(r'CODING_CLI_BINARIES=\(([^)]+)\)', catalog).group(1).split()
        provider_names = {'claude': 'claude-code', 'codex': 'codex-cli', 'cursor-agent': 'cursor-cli', 'pi': 'pi-cli', 'muse': 'muse-cli', 'agy': 'agy-cli'}
        source = (ROOT.parents[1]/'agent_go/cmd/server/llm_config_handlers.go').read_text()
        offered = re.findall(r'"([^"]+)"', re.search(r'var supportedLLMProviders = \[\]string\{([^}]+)\}', source).group(1))
        self.assertCountEqual([provider_names[x] for x in binaries], offered)


if __name__ == '__main__':
    unittest.main()
