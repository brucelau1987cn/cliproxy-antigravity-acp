import contextlib
import importlib.util
import io
import pathlib
import tempfile
import unittest
from unittest.mock import patch

ROOT = pathlib.Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('init_compose', ROOT / 'scripts/init-compose.py')
assert spec is not None and spec.loader is not None
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

class InitComposeTests(unittest.TestCase):
    @patch.object(module.os, 'chown')
    @patch.object(module.subprocess, 'run')
    @patch.object(module.os, 'geteuid', return_value=0)
    def test_first_install_and_repeat_keep_credentials(self, uid, run, chown):
        run.return_value.returncode = 0
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / 'deploy').mkdir()
            (root / 'deploy/cpa-compose.example.yaml').write_text((ROOT / 'deploy/cpa-compose.example.yaml').read_text())
            with contextlib.redirect_stdout(io.StringIO()):
                module.initialize(root, True)
                token = (root / 'state/bridge-token').read_bytes()
                config = (root / 'config.yaml').read_bytes()
                module.initialize(root, True)
            self.assertEqual(token, (root / 'state/bridge-token').read_bytes())
            self.assertEqual(config, (root / 'config.yaml').read_bytes())
            self.assertNotIn(b'CHANGE_ME', config)
            self.assertEqual((root / 'config.yaml').stat().st_mode & 0o777, 0o600)
            chown.assert_any_call(root / 'state/home', 10001, 10001)

    @patch.object(module.os, 'chown')
    @patch.object(module.os, 'geteuid', return_value=0)
    def test_invalid_existing_token_is_not_overwritten(self, uid, chown):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / 'state').mkdir()
            (root / 'state/bridge-token').write_text('bad')
            with self.assertRaisesRegex(RuntimeError, 'invalid'):
                module.initialize(root)
            self.assertEqual((root / 'state/bridge-token').read_text(), 'bad')

    @patch.object(module.os, 'geteuid', return_value=0)
    def test_reject_symlinked_state_before_writing(self, uid):
        with tempfile.TemporaryDirectory() as tmp, tempfile.TemporaryDirectory() as outside:
            root = pathlib.Path(tmp)
            (root / 'state').symlink_to(outside, target_is_directory=True)
            with self.assertRaisesRegex(RuntimeError, 'symlink'):
                module.initialize(root)
            self.assertEqual(list(pathlib.Path(outside).iterdir()), [])

if __name__ == '__main__':
    unittest.main()
