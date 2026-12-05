import pathlib
import unittest
import yaml

ROOT = pathlib.Path(__file__).resolve().parents[1]

class ContainerDeliveryTests(unittest.TestCase):
    def test_compose_uses_published_image_without_local_build(self):
        data = yaml.safe_load((ROOT / 'compose.yaml').read_text())
        bridge = data['services']['bridge']
        self.assertIn('ghcr.io/brucelau1987cn/cliproxy-antigravity-acp', bridge['image'])
        self.assertNotIn('build', bridge)
        self.assertEqual(bridge['environment']['ACP_CLI_BOOTSTRAP'], 'true')
        self.assertTrue(bridge.get('healthcheck'))
        self.assertNotIn('ports', bridge)

    def test_full_compose_updates_cpa_plugin_with_image(self):
        data = yaml.safe_load((ROOT / 'compose.full.yaml').read_text())
        cpa = data['services']['cpa']
        self.assertIn('ghcr.io/brucelau1987cn/cliproxy-antigravity-acp', cpa['image'])
        self.assertIn('cpa-latest', cpa['image'])
        self.assertNotIn('build', cpa)
        self.assertNotIn('./state/plugins:/opt/acp/plugins', cpa['volumes'])
        self.assertIn('compose.yaml', data['include'])

    def test_image_builds_source_and_does_not_redistribute_official_cli(self):
        dockerfile = (ROOT / 'Dockerfile').read_text()
        self.assertIn('AS builder', dockerfile)
        self.assertIn('AS cpa', dockerfile)
        self.assertIn('AS bridge', dockerfile)
        self.assertNotIn('COPY bin/agy', dockerfile)
        self.assertIn('go build', dockerfile)
        self.assertIn('antigravity-acp-v${VERSION}.so', dockerfile)

    def test_smoke_exercises_real_cpa_plugin_routes(self):
        script = (ROOT / 'scripts/smoke-images.sh').read_text()
        self.assertIn('scripts/smoke-cpa.py', script)
        helper = (ROOT / 'scripts/smoke-cpa.py').read_text()
        for path in ('/status', '/model-policy', '/cli/status', '/cli/update'):
            self.assertIn(path, helper)

    def test_publish_workflow_uses_same_commit_for_both_images(self):
        text = (ROOT / '.github/workflows/container.yml').read_text()
        data = yaml.safe_load(text)
        self.assertEqual(data['permissions'], {'contents': 'read'})
        self.assertIn('packages: write', text)
        self.assertIn('persist-credentials: false', text)
        self.assertIn('linux/amd64', text)
        self.assertIn('target: bridge', text)
        self.assertIn('target: cpa', text)
        self.assertIn('go test', text)
        self.assertNotIn('pull_request_target', text)

if __name__ == '__main__':
    unittest.main()
