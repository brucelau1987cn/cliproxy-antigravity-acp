#!/usr/bin/env python3
"""Verify the published CPA's real plugin loading against an existing smoke Bridge."""
import argparse
import json
from pathlib import Path
import secrets
import subprocess
import time
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('image')
    parser.add_argument('version')
    parser.add_argument('bridge')
    parser.add_argument('directory')
    args = parser.parse_args()
    root = Path(args.directory).resolve()
    admin = secrets.token_hex(32)
    # JSON is a valid YAML subset; no PyYAML runtime dependency is required.
    config = {'host': '0.0.0.0', 'port': 8317,
              'auth-dir': '/root/.cli-proxy-api', 'api-keys': [secrets.token_hex(32)],
              'remote-management': {'allow-remote': True, 'secret-key': admin, 'disable-control-panel': True},
              'plugins': {'enabled': True, 'dir': '/opt/acp/plugins', 'configs': {
                  'antigravity-acp': {'enabled': True, 'bridge_url': 'http://127.0.0.1:8328',
                                     'token_file': '/run/acp-token', 'cpa_config_file': '/CLIProxyAPI/config.yaml'}}}}
    target = root / 'cpa-config.yaml'
    target.write_text(json.dumps(config))
    target.chmod(0o600)
    name = args.bridge + '-cpa'
    try:
        subprocess.run(['docker', 'run', '-d', '--name', name, '--network', 'container:' + args.bridge,
                        '-v', str(target) + ':/CLIProxyAPI/config.yaml',
                        '-v', str(root / 'token') + ':/run/acp-token:ro', args.image + ':cpa-' + args.version],
                       check=True, capture_output=True)
        data = json.loads(subprocess.check_output(['docker', 'inspect', args.bridge], text=True))[0]
        ip = next(iter(data['NetworkSettings']['Networks'].values()))['IPAddress']
        base = 'http://' + ip + ':8317/v0/management/plugins/antigravity-acp'

        def request(path, body=None):
            req = Request(base + path, data=None if body is None else json.dumps(body).encode(),
                          headers={'Authorization': 'Bearer ' + admin, 'Content-Type': 'application/json'})
            with urlopen(req, timeout=8) as reply:
                return json.loads(reply.read())

        for _ in range(60):
            try:
                status = request('/status')
                if status['plugin_version'] == args.version and status['bridge']['online']:
                    break
            except (HTTPError, URLError, OSError, ValueError, KeyError):
                pass
            time.sleep(1)
        else:
            raise RuntimeError('published CPA plugin did not become online')
        cli = request('/cli/status')
        assert cli.get('current_version'), 'official CLI missing'
        policy = {'mode': 'allowlist', 'allowlist': [], 'denylist': []}
        request('/model-policy', policy)
        assert request('/model-policy')['policy'] == policy
        result = request('/cli/update', {})
        assert result['state'] == 'updating', 'async update did not cross plugin boundary'
        print('Published CPA plugin load / policy save-readback / CLI status-update proxy: PASS')
    finally:
        subprocess.run(['docker', 'container', 'rm', '-f', name], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


if __name__ == '__main__':
    main()
