"""Offline registry safety tests; HTTP is the only mocked boundary."""
import base64
import importlib.util
import io
import json
import os
import pathlib
import subprocess
import tempfile
import unittest
from email.message import Message
from inspect import signature


class FakeHTTP:
    def __init__(self, routes):
        self.routes = routes
        self.calls = []

    def __call__(self, url, headers):
        self.calls.append((url, headers))
        if url not in self.routes:
            raise AssertionError('unexpected HTTP request: ' + url)
        result = self.routes[url]
        if isinstance(result, Exception):
            raise result
        return result


def response(status=200, **body):
    return status, json.dumps(body).encode()


BASE = 'https://ghcr.io/v2/owner/repo/'
AUTH = 'https://ghcr.io/token?service=ghcr.io&scope=repository%3Aowner%2Frepo%3Apull'


def registry(guard, routes):
    http = FakeHTTP({AUTH: response(token='scoped-token'), **routes})
    return guard.Registry('ghcr.io/owner/repo', 'actor', 'secret', request=http), http

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = ROOT / 'scripts/registry-guard.py'


def load_guard():
    if not SCRIPT.exists():
        raise AssertionError('registry-guard.py safety implementation is missing')
    spec = importlib.util.spec_from_file_location('registry_guard', SCRIPT)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class RegistryGuardTests(unittest.TestCase):
    def test_only_authenticated_404_allows_both_immutable_tags(self):
        guard = load_guard()
        self.assertTrue(hasattr(guard, 'Registry'), 'authenticated registry gate is missing')
        client, http = registry(guard, {
            BASE + 'manifests/0.15.0': response(404),
            BASE + 'manifests/cpa-0.15.0': response(404),
        })
        client.require_unpublished('0.15.0')
        self.assertEqual(len(http.calls), 3)
        expected = base64.b64encode(b'actor:secret').decode()
        self.assertEqual(http.calls[0][1]['Authorization'], 'Basic ' + expected)
        self.assertEqual(http.calls[1][1]['Authorization'], 'Bearer scoped-token')

    def test_existing_or_uncertain_immutable_tags_fail_closed(self):
        guard = load_guard()
        for tag in ('0.15.0', 'cpa-0.15.0'):
            for status in (200, 301, 401, 403, 429, 500, 503):
                with self.subTest(tag=tag, status=status):
                    routes = {BASE + 'manifests/0.15.0': response(404),
                              BASE + 'manifests/cpa-0.15.0': response(404)}
                    routes[BASE + 'manifests/' + tag] = response(status)
                    client, _ = registry(guard, routes)
                    with self.assertRaises(guard.GuardError):
                        client.require_unpublished('0.15.0')
        client, _ = registry(guard, {BASE + 'manifests/0.15.0': TimeoutError('secret')})
        with self.assertRaisesRegex(guard.GuardError, '^registry network request failed$'):
            client.require_unpublished('0.15.0')

    def test_authentication_must_succeed_even_if_tag_would_be_404(self):
        guard = load_guard()
        for result in (response(401), response(403), response(404), response(500),
                       response(), (200, b'not json'), response(token=''),
                       response(token=123), TimeoutError('secret')):
            with self.subTest(result=result):
                http = FakeHTTP({AUTH: result})
                with self.assertRaises(guard.GuardError) as caught:
                    guard.Registry('ghcr.io/owner/repo', 'actor', 'secret', request=http)
                self.assertNotIn('secret', str(caught.exception))
        for actor, token in (('', 'secret'), ('actor', '')):
            with self.assertRaises(guard.GuardError):
                guard.Registry('ghcr.io/owner/repo', actor, token, request=FakeHTTP({}))

    def test_promotion_allows_first_release_only_when_both_latest_are_absent(self):
        guard = load_guard()
        client, _ = registry(guard, {BASE + 'manifests/latest': response(404),
                                    BASE + 'manifests/cpa-latest': response(404)})
        self.assertTrue(hasattr(client, 'should_promote'), 'promotion gate is missing')
        self.assertTrue(client.should_promote('0.15.0'))

    def test_promotion_compares_annotation_versions_numerically_and_strictly(self):
        guard = load_guard()
        for current, candidate, expected in [('0.9.0', '0.15.0', True),
                                              ('0.15.0', '0.9.0', False),
                                              ('0.15.0', '0.15.0', False),
                                              ('1.0.0', '0.99.0', False)]:
            with self.subTest(current=current, candidate=candidate):
                manifest = response(schemaVersion=2, annotations={
                    'org.opencontainers.image.version': current})
                client, _ = registry(guard, {BASE + 'manifests/latest': manifest,
                                            BASE + 'manifests/cpa-latest': manifest})
                self.assertEqual(client.should_promote(candidate), expected)

    def test_latest_pair_must_be_consistent_and_readable(self):
        guard = load_guard()
        good = response(schemaVersion=2, annotations={'org.opencontainers.image.version': '0.14.0'})
        for bad in (response(404), response(401), response(403), response(500),
                    (200, b'broken'), response(schemaVersion=2),
                    response(schemaVersion=2, annotations={'org.opencontainers.image.version': 'bad'}),
                    response(schemaVersion=2, annotations={'org.opencontainers.image.version': '0.13.0'})):
            for reverse in (False, True):
                with self.subTest(bad=bad, reverse=reverse):
                    left, right = (bad, good) if reverse else (good, bad)
                    client, _ = registry(guard, {BASE + 'manifests/latest': left,
                                                BASE + 'manifests/cpa-latest': right})
                    with self.assertRaises(guard.GuardError):
                        client.should_promote('0.15.0')

    def test_buildx_index_reads_runtime_config_ignoring_attestations(self):
        guard = load_guard()
        digest = 'sha256:' + '1' * 64
        config = 'sha256:' + '2' * 64
        index = response(schemaVersion=2, mediaType='application/vnd.oci.image.index.v1+json', manifests=[
            {'digest': digest, 'platform': {'os': 'linux', 'architecture': 'amd64'}},
            {'digest': 'sha256:' + '3' * 64,
             'platform': {'os': 'unknown', 'architecture': 'unknown'},
             'annotations': {'vnd.docker.reference.type': 'attestation-manifest'}},
        ])
        routes = {BASE + 'manifests/latest': index, BASE + 'manifests/cpa-latest': index,
                  BASE + 'manifests/' + digest: response(schemaVersion=2, config={'digest': config}),
                  BASE + 'blobs/' + config: response(config={'Labels': {
                      'org.opencontainers.image.version': '0.9.0'}})}
        client, http = registry(guard, routes)
        self.assertTrue(client.should_promote('0.15.0'))
        self.assertTrue(any(url == BASE + 'blobs/' + config for url, _ in http.calls))

    def test_cli_validates_source_before_network_and_outputs_decision(self):
        guard = load_guard()
        self.assertTrue(hasattr(guard, 'main'), 'guard CLI is missing')
        out, err = io.StringIO(), io.StringIO()
        env = {'GITHUB_REF_TYPE': 'tag', 'GITHUB_REF_NAME': 'v0.15.0',
               'GITHUB_ACTOR': 'actor', 'GHCR_TOKEN': 'secret'}
        http = FakeHTTP({AUTH: response(token='scoped-token'),
                         BASE + 'manifests/latest': response(404),
                         BASE + 'manifests/cpa-latest': response(404)})
        args = ['promotion', '--image', 'ghcr.io/owner/repo', '--version', '0.15.0']
        self.assertEqual(guard.main(args, env=env, request=http, stdout=out, stderr=err), 0)
        self.assertEqual(out.getvalue(), 'promote=true\n')
        self.assertEqual(err.getvalue(), '')
        env['GITHUB_REF_TYPE'] = 'branch'
        self.assertEqual(guard.main(args, env=env, request=FakeHTTP({}),
                                    stdout=out, stderr=err), 1)
        self.assertNotIn('secret', err.getvalue())
        self.assertIn('matching VERSION', err.getvalue())

    def test_workflow_pins_source_and_gates_all_writes(self):
        import yaml
        data = yaml.safe_load((ROOT / '.github/workflows/container.yml').read_text())
        trigger = data.get('on', data.get(True))
        self.assertNotIn('workflow_dispatch', trigger)
        self.assertEqual(data['permissions'], {'contents': 'read'})
        self.assertFalse(data['concurrency']['cancel-in-progress'])
        for name in ('test', 'publish'):
            job = data['jobs'][name]
            checkout = next(step for step in job['steps'] if step.get('uses', '').startswith('actions/checkout@'))
            self.assertEqual(checkout['with']['ref'], '${{ github.sha }}')
            self.assertIs(checkout['with']['persist-credentials'], False)
        publish = data['jobs']['publish']
        self.assertEqual(publish['permissions'], {'contents': 'read', 'packages': 'write'})
        steps = publish['steps']
        preflight = next(i for i, step in enumerate(steps) if 'registry-guard.py unpublished' in step.get('run', ''))
        build = next(i for i, step in enumerate(steps) if step.get('uses', '').startswith('docker/build-push-action@'))
        smoke = next(i for i, step in enumerate(steps) if 'scripts/smoke-images.sh' in step.get('run', ''))
        gate = next(i for i, step in enumerate(steps) if 'registry-guard.py promotion' in step.get('run', ''))
        promote = next(i for i, step in enumerate(steps) if 'imagetools create' in step.get('run', ''))
        self.assertLess(preflight, build)
        self.assertLess(smoke, gate)
        self.assertLess(gate, promote)
        self.assertIn("outputs.promote == 'true'", steps[promote]['if'])
        for i in (preflight, gate):
            self.assertEqual(steps[i]['env']['GHCR_TOKEN'], '${{ secrets.GITHUB_TOKEN }}')
            self.assertEqual(steps[i]['env']['GITHUB_ACTOR'], '${{ github.actor }}')
        version_step = next(step for step in steps if step.get('id') == 'version')
        self.assertIn('[[ "$GITHUB_REF_TYPE" == tag ]]', version_step['run'])
        self.assertIn('[[ "$GITHUB_REF_NAME" == "v$version" ]]', version_step['run'])
        test_steps = data['jobs']['test']['steps']
        install = next(i for i, step in enumerate(test_steps)
                       if 'npm install --prefix "$RUNNER_TEMP/acp-test-deps" jsdom@24.1.3' in step.get('run', ''))
        ui = next(i for i, step in enumerate(test_steps)
                  if 'NODE_PATH="$RUNNER_TEMP/acp-test-deps/node_modules" node --test management-center/modelPolicyUI.test.cjs'
                  in step.get('run', ''))
        self.assertLess(install, ui)

    def test_blob_redirect_strips_auth_and_rejects_insecure_targets(self):
        from urllib.error import HTTPError
        guard = load_guard()
        url = BASE + 'blobs/sha256:' + '2' * 64
        for target, allowed in [('https://storage.example.test/blob?signature=x', True),
                                ('http://storage.example.test/blob', False),
                                ('https://user:pass@storage.example.test/blob', False)]:
            calls = []

            class Result(io.BytesIO):
                status = 200

            def open_url(request, timeout):
                calls.append(request)
                headers = Message()
                headers['Location'] = target
                if len(calls) == 1:
                    raise HTTPError(url, 307, 'redirect', headers, None)
                return Result(b'{"config": {}}')

            with self.subTest(target=target):
                self.assertTrue('open_url' in signature(guard.http_get).parameters,
                                'secure blob redirect transport is missing')
                status, _ = guard.http_get(url, {'Authorization': 'Bearer secret'}, open_url=open_url)
                if allowed:
                    self.assertEqual(status, 200)
                    self.assertEqual(calls[1].full_url, target)
                    self.assertFalse(calls[1].has_header('Authorization'))
                else:
                    self.assertEqual(status, 307)
                    self.assertEqual(len(calls), 1)

    def test_index_and_config_metadata_cannot_disagree_or_be_unreadable(self):
        guard = load_guard()
        digest = 'sha256:' + '1' * 64
        config = 'sha256:' + '2' * 64
        index = response(schemaVersion=2, annotations={'org.opencontainers.image.version': '0.14.0'},
                         manifests=[{'digest': digest, 'platform': {'os': 'linux', 'architecture': 'amd64'}}])
        for blob in (response(404), response(403), response(500), (200, b'not json'),
                     response(config={}), response(config={'Labels': None}),
                     response(config={'Labels': {'org.opencontainers.image.version': '0.13.0'}})):
            with self.subTest(blob=blob):
                client, _ = registry(guard, {
                    BASE + 'manifests/latest': index, BASE + 'manifests/cpa-latest': index,
                    BASE + 'manifests/' + digest: response(schemaVersion=2, config={'digest': config}),
                    BASE + 'blobs/' + config: blob,
                })
                with self.assertRaises(guard.GuardError):
                    client.should_promote('0.15.0')

    def test_malformed_index_descriptors_fail_closed_without_extra_http(self):
        guard = load_guard()
        for manifests in ([], {}, [None], [{'digest': 42}], [{'digest': '../../token'}],
                          [{'digest': 'sha256:' + '1' * 64, 'platform': None}],
                          [{'platform': {'os': 'unknown', 'architecture': 'unknown'}}]):
            with self.subTest(manifests=manifests):
                index = response(schemaVersion=2, manifests=manifests)
                client, _ = registry(guard, {BASE + 'manifests/latest': index,
                                            BASE + 'manifests/cpa-latest': index})
                with self.assertRaises(guard.GuardError):
                    client.should_promote('0.15.0')

    def test_workflow_version_reader_does_not_join_malformed_lines(self):
        import yaml
        data = yaml.safe_load((ROOT / '.github/workflows/container.yml').read_text())
        shell = next(step['run'] for step in data['jobs']['publish']['steps']
                     if step.get('id') == 'version')
        scratch = os.environ.get('TMPDIR', os.environ.get('RUNNER_TEMP', pathlib.Path.home() / '.hermes/cache/scratch'))
        for content, expected in [('0.15.0\n', 0), ('0.\n15.0\n', 1)]:
            with self.subTest(content=content), tempfile.TemporaryDirectory(dir=scratch) as directory:
                path = pathlib.Path(directory)
                (path / 'VERSION').write_text(content)
                env = {**os.environ, 'GITHUB_REF_TYPE': 'tag', 'GITHUB_REF_NAME': 'v0.15.0',
                       'GITHUB_REPOSITORY': 'Owner/Repo', 'GITHUB_OUTPUT': str(path / 'output')}
                result = subprocess.run(['bash', '-c', shell], cwd=path, env=env,
                                        capture_output=True, text=True)
                self.assertEqual(result.returncode, expected, result.stderr)

    def test_release_requires_matching_tag_and_canonical_version(self):
        guard = load_guard()
        self.assertEqual(guard.validate_release('0.15.0', 'tag', 'v0.15.0'), (0, 15, 0))
        for version, ref_type, ref_name in [
            ('0.15.0', 'branch', 'main'),
            ('0.15.0', 'tag', 'v0.14.0'),
            ('0.15', 'tag', 'v0.15'),
            ('01.15.0', 'tag', 'v01.15.0'),
            ('0.15.0-rc1', 'tag', 'v0.15.0-rc1'),
            ('0.15.0\n', 'tag', 'v0.15.0\n'),
        ]:
            with self.subTest(version=version, ref=ref_name):
                with self.assertRaises(guard.GuardError):
                    guard.validate_release(version, ref_type, ref_name)


if __name__ == '__main__':
    unittest.main()
