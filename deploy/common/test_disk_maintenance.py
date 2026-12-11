import importlib.util
import os
from pathlib import Path
import tempfile
import time
import unittest

spec = importlib.util.spec_from_file_location('disk', Path(__file__).with_name('disk-maintenance.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class DiskMaintenanceTest(unittest.TestCase):
    # Data-deletion rule (PLAT-746-799): only caches of idle chats go; history, logins,
    # browser profiles, active chats, open chats and linked targets stay.
    def test_removes_only_idle_chat_caches(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            outside = root / 'outside'
            outside.mkdir()
            (outside / 'keep').write_text('x')
            old = time.time() - 30 * 86400
            removed = ['.cache/pip/p', '.cache/camoufox/browsers/b', '.npm/_cacache/c', 'tmp/t']
            kept = ['.claude/projects/session.jsonl', '.claude/.credentials.json', '.config/auth.json',
                    '.cache/ms-playwright/mcp-chrome-profile/Cookies', '.cache/huggingface/token']

            def chat(name, mtime):
                home = root / 'srv/app/state/cli-runtimes/v1' / name / '.sandbox-cache/cli-home/claude-code'
                for rel in removed + kept:
                    path = home / rel
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_text('x')
                    os.utime(path, (mtime, mtime))
                return home

            idle, fresh, opened = chat('idle', old), chat('fresh', time.time()), chat('open', old)
            linked = chat('linked', old)
            os.symlink(outside, linked / '.cache/uv')
            project = root / 'srv/app/data/project/.sandbox-cache/npm/_cacache/c'
            project.parent.mkdir(parents=True)
            project.write_text('x')
            os.utime(project, (old, old))
            module.clean_chats(str(root / 'srv'), {str(opened)}, True, time.time())
            for rel in removed:
                self.assertFalse((idle / rel).exists(), rel)
                self.assertTrue((fresh / rel).exists(), rel)
                self.assertTrue((opened / rel).exists(), rel)
            for rel in kept:
                self.assertTrue((idle / rel).exists(), rel)
            self.assertTrue((outside / 'keep').exists())
            self.assertTrue(project.exists())

    # #7108: whole runtime folders go after RUNTIME_IDLE_DAYS unused, deleted chats' folders at once;
    # a folder a live process points at, a recent one, a symlink and any other name stay.
    def test_prunes_idle_and_deleted_runtime_folders(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            old, recent = time.time() - 40 * 86400, time.time() - 10 * 86400
            digest = lambda c: c * 64

            def runtime(base, name, mtime):
                path = root / base / name
                for rel in ('.sandbox-cache/cli-home/claude-code/.claude/projects/s.jsonl', '.agents/skills/x/SKILL.md'):
                    (path / rel).parent.mkdir(parents=True, exist_ok=True)
                    (path / rel).write_text('x')
                    os.utime(path / rel, (mtime, mtime))
                return path

            legacy, slot = 'app/state/cli-runtimes/v1', 'app/slots/state/slot01/cli-runtimes/v1'
            idle_legacy = runtime(legacy, digest('a'), old)
            idle_slot = runtime(slot, digest('b'), old)
            deleted = runtime(slot, '.deleted-' + digest('c') + '-1', time.time())
            fresh = runtime(slot, digest('d'), recent)
            opened = runtime(slot, digest('e'), old)
            opened_deleted = runtime(slot, '.deleted-' + digest('f') + '-2', old)
            other = runtime(slot, 'not-a-digest', old)
            outside = runtime('outside', digest('g'), old)
            os.symlink(outside, root / slot / digest('1'))
            live = {str(opened / '.sandbox-cache'), str(opened_deleted)}

            module.prune_runtimes(str(root), live, False, time.time())
            self.assertTrue(idle_legacy.exists() and deleted.exists(), 'report-only run removed something')

            module.prune_runtimes(str(root), live, True, time.time())
            for gone in (idle_legacy, idle_slot, deleted):
                self.assertFalse(gone.exists(), gone)
            for kept in (fresh, opened, opened_deleted, other, outside / '.agents/skills/x/SKILL.md'):
                self.assertTrue(kept.exists(), kept)
            self.assertTrue((root / slot / digest('1')).is_symlink())


if __name__ == '__main__':
    unittest.main()
