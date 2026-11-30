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


if __name__ == '__main__':
    unittest.main()
