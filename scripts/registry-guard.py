#!/usr/bin/env python3
"""Fail-closed GHCR release gates. This script never writes to the registry."""
import argparse
import base64
import json
import os
import re
import sys
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode, urljoin, urlsplit
from urllib.request import Request, build_opener, HTTPRedirectHandler


class GuardError(Exception):
    """A release safety condition could not be established."""


class NoRedirect(HTTPRedirectHandler):
    # Never forward an Authorization header to a registry-provided redirect.
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def http_get(url, headers, *, open_url=None):
    open_url = build_opener(NoRedirect).open if open_url is None else open_url
    # GHCR may redirect config blobs to signed storage URLs. Only follow blob
    # redirects, always over HTTPS, without any registry authorization headers.
    blob_request = '/blobs/' in urlsplit(url).path
    for _ in range(6):
        try:
            with open_url(Request(url, headers=headers), timeout=30) as result:
                return result.status, result.read()
        except HTTPError as error:
            if blob_request and error.code in (301, 302, 303, 307, 308):
                target = urljoin(url, error.headers.get('Location', ''))
                parsed = urlsplit(target)
                if parsed.scheme == 'https' and parsed.hostname and not parsed.username and not parsed.password:
                    url, headers = target, {}
                    continue
            return error.code, b''
        except (URLError, OSError, TimeoutError):
            raise GuardError('registry network request failed') from None
    raise GuardError('registry redirect limit exceeded')


class Registry:
    def __init__(self, image, username, password, request=http_get):
        if not re.fullmatch(r'ghcr\.io/[a-z0-9][a-z0-9_.-]*/[a-z0-9][a-z0-9_./-]*', image):
            raise GuardError('expected a lowercase ghcr.io/owner/image path')
        if not username or not password:
            raise GuardError('GITHUB_ACTOR and GHCR_TOKEN are required')
        self.base = 'https://ghcr.io/v2/' + image.removeprefix('ghcr.io/') + '/'
        self.request = request
        scope = 'repository:' + image.removeprefix('ghcr.io/') + ':pull'
        url = 'https://ghcr.io/token?' + urlencode({'service': 'ghcr.io', 'scope': scope})
        credentials = base64.b64encode((username + ':' + password).encode()).decode()
        status, body = self._get(url, {'Authorization': 'Basic ' + credentials})
        if status != 200:
            raise GuardError('GHCR authentication failed (HTTP %s)' % status)
        token = self._json(body).get('token')
        if not isinstance(token, str) or not token:
            raise GuardError('GHCR authentication returned no token')
        self.headers = {
            'Authorization': 'Bearer ' + token,
            'Accept': ', '.join([
                'application/vnd.oci.image.index.v1+json',
                'application/vnd.oci.image.manifest.v1+json',
                'application/vnd.docker.distribution.manifest.list.v2+json',
                'application/vnd.docker.distribution.manifest.v2+json',
            ]),
        }

    def _get(self, url, headers):
        try:
            return self.request(url, headers)
        except (URLError, OSError, TimeoutError):
            raise GuardError('registry network request failed') from None

    @staticmethod
    def _json(body):
        try:
            value = json.loads(body)
        except (ValueError, TypeError):
            raise GuardError('registry returned invalid JSON') from None
        if not isinstance(value, dict):
            raise GuardError('registry returned a non-object JSON document')
        return value

    def _document(self, kind, reference, missing_ok=False):
        status, body = self._get(self.base + kind + '/' + reference, self.headers)
        if status == 404 and missing_ok:
            return None
        if status != 200:
            raise GuardError('cannot read registry %s (HTTP %s)' % (kind, status))
        return self._json(body)

    @staticmethod
    def _digest(descriptor):
        digest = descriptor.get('digest') if isinstance(descriptor, dict) else None
        if not isinstance(digest, str) or not re.fullmatch(r'sha256:[a-f0-9]{64}', digest):
            raise GuardError('invalid registry descriptor digest')
        return digest

    def _version(self, document, depth=0):
        if depth > 4:
            raise GuardError('registry manifest nesting is too deep')
        annotations = document.get('annotations', {})
        if not isinstance(annotations, dict):
            raise GuardError('invalid version annotations')
        versions = []
        if 'org.opencontainers.image.version' in annotations:
            versions.append(parse_version(annotations['org.opencontainers.image.version']))
        if 'manifests' in document:
            descriptors = document['manifests']
            if not isinstance(descriptors, list) or not descriptors:
                raise GuardError('empty or invalid registry index')
            runtime_count = 0
            for descriptor in descriptors:
                if not isinstance(descriptor, dict):
                    raise GuardError('invalid registry index descriptor')
                platform = descriptor.get('platform', {})
                metadata = descriptor.get('annotations', {})
                if not isinstance(platform, dict) or not isinstance(metadata, dict):
                    raise GuardError('invalid registry index metadata')
                if metadata.get('vnd.docker.reference.type') == 'attestation-manifest':
                    continue
                if platform.get('os') == 'unknown' and platform.get('architecture') == 'unknown':
                    continue
                runtime_count += 1
                child = self._document('manifests', self._digest(descriptor))
                versions.append(self._version(child, depth + 1))
            if not runtime_count:
                raise GuardError('registry index contains no runtime manifests')
        elif 'config' in document:
            config = self._document('blobs', self._digest(document['config']))
            runtime = config.get('config', {})
            if not isinstance(runtime, dict) or not isinstance(runtime.get('Labels', {}), dict):
                raise GuardError('invalid runtime config labels')
            versions.append(parse_version(runtime.get('Labels', {}).get('org.opencontainers.image.version')))
        if not versions:
            raise GuardError('registry image has no stable version metadata')
        if any(version != versions[0] for version in versions):
            raise GuardError('inconsistent image version metadata')
        return versions[0]

    def should_promote(self, version):
        candidate = parse_version(version)
        documents = [self._document('manifests', tag, missing_ok=True)
                     for tag in ('latest', 'cpa-latest')]
        if documents == [None, None]:
            return True
        if any(document is None for document in documents):
            raise GuardError('inconsistent latest pair: one tag is missing')
        versions = [self._version(document) for document in documents]
        if versions[0] != versions[1]:
            raise GuardError('inconsistent latest pair: versions differ')
        return candidate > versions[0]

    def require_unpublished(self, version):
        parse_version(version)
        for tag in (version, 'cpa-' + version):
            status, _ = self._get(self.base + 'manifests/' + tag, self.headers)
            if status == 200:
                raise GuardError('immutable tag already exists: ' + tag)
            if status != 404:
                raise GuardError('cannot establish tag absence: %s (HTTP %s)' % (tag, status))


def parse_version(version):
    if not isinstance(version, str) or not re.fullmatch(r'(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)', version):
        raise GuardError('expected a canonical stable MAJOR.MINOR.PATCH version')
    return tuple(map(int, version.split('.')))


def validate_release(version, ref_type, ref_name):
    parsed = parse_version(version)
    if ref_type != 'tag' or ref_name != 'v' + version:
        raise GuardError('release requires a vVERSION tag exactly matching VERSION')
    return parsed


def main(argv=None, *, env=None, request=http_get, stdout=None, stderr=None):
    env = os.environ if env is None else env
    stdout = sys.stdout if stdout is None else stdout
    stderr = sys.stderr if stderr is None else stderr
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('mode', choices=['unpublished', 'promotion'])
    parser.add_argument('--image', required=True)
    parser.add_argument('--version', required=True)
    args = parser.parse_args(argv)
    try:
        validate_release(args.version, env.get('GITHUB_REF_TYPE'), env.get('GITHUB_REF_NAME'))
        registry = Registry(args.image, env.get('GITHUB_ACTOR'), env.get('GHCR_TOKEN'), request=request)
        if args.mode == 'unpublished':
            registry.require_unpublished(args.version)
        else:
            print('promote=' + str(registry.should_promote(args.version)).lower(), file=stdout)
        return 0
    except GuardError as error:
        print('registry guard: ' + str(error), file=stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
