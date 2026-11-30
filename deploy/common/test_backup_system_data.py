"""Run the real daily backup script against a throwaway server layout."""
import gzip
import shutil
import sqlite3
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parent / 'backup-system-data.sh'


def make_db(path, table):
    path.parent.mkdir(parents=True, exist_ok=True)
    con = sqlite3.connect(path)
    con.execute(f'CREATE TABLE {table} (id INTEGER)')
    con.commit()
    con.close()


@unittest.skipUnless(shutil.which('sqlite3'), 'needs the sqlite3 command line tool')
class BackupSystemDataTest(unittest.TestCase):
    def test_vault_database_its_key_and_brain_access_are_backed_up(self):
        # #4961: the backup reported failed=0 while Vault's configuration database (in its chat project) was skipped.
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            docs, state = root / 'docs', root / 'state'
            make_db(docs / 'Chats/CapLayer/db/gateway.sqlite', 'vault_secrets')
            make_db(state / 'knowledgebase/abc/private/access.sqlite', 'access')
            make_db(state / 'vault/audit.sqlite', 'audit')
            (state / 'vault/gateway.sqlite.key').write_text('example-key')
            result = subprocess.run(['bash', str(SCRIPT)], env={'PATH': '/usr/bin:/bin:/usr/local/bin', 'DOCS_ROOT': str(docs), 'STATE_ROOT': str(state)},
                                    capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            [day] = (state / 'backups/daily').iterdir()
            names = {p.name for p in day.iterdir()}
            vault = next(n for n in names if n.endswith('Chats_CapLayer_db_gateway.sqlite.gz'))
            self.assertTrue(any(n.endswith('private_access.sqlite.gz') for n in names), names)
            self.assertTrue(any(n.endswith('vault_audit.sqlite.gz') for n in names), names)
            key = next(p for p in day.iterdir() if p.name.endswith('vault_gateway.sqlite.key'))
            self.assertEqual(key.read_text(), 'example-key')
            self.assertEqual(key.stat().st_mode & 0o777, 0o600)
            restored = root / 'restored.sqlite'
            restored.write_bytes(gzip.decompress((day / vault).read_bytes()))
            tables = [r[0] for r in sqlite3.connect(restored).execute("SELECT name FROM sqlite_master WHERE type='table'")]
            self.assertEqual(tables, ['vault_secrets'])


if __name__ == '__main__':
    unittest.main()
