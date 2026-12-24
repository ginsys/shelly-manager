"""scripts/site/hooks.py, run by `make site` (and so by test.yml's `site` job and pages.yml).

The strict build validates the links that become site links; these cases cover the rest: the
GitHub fallback, excluded pages, queries, encoding, images, link syntax in code and
repeated-heading anchors. They use real repository files, so a case fails if a file it names moves.
"""

import re
import sys
import unittest
from pathlib import Path

import markdown
from mkdocs.config import load_config
from pymdownx.slugs import slugify

ROOT = Path(__file__).resolve().parent.parent.parent
sys.path.insert(0, str(ROOT / 'scripts' / 'site'))
import hooks

GITHUB = 'https://github.com/ginsys/shelly-manager/'
GO_MOD = GITHUB + 'blob/main/go.mod'
AGENT = 'deploy/docker/agent/compose.yaml'


def setUpModule():
    # The real exclude_docs patterns and mounts.
    hooks.on_config(load_config(str(ROOT / 'mkdocs.yml')))
    hooks._mounted.update(hooks._mounts())


class RewriteTest(unittest.TestCase):
    def check(self, destination, source, page, expected):
        self.assertEqual(hooks._rewrite(destination, source, page), expected)

    def test_site_links(self):
        self.check('docs/guides/sma-format.md#x', 'README.md', 'index.md', 'guides/sma-format.md#x')
        self.check(GITHUB + 'blob/main/ARCHITECTURE.md#a', 'docs/api/api-overview.md',
                   'api/api-overview.md', '../architecture.md#a')
        self.check('../../README.md#version', 'docs/guides/upgrade-and-rollback.md',
                   'guides/upgrade-and-rollback.md', '../index.md#version')
        # `/README.md` excludes the top one only.
        self.check('docs/development/README.md', 'README.md', 'index.md', 'development/README.md')

    def test_github_fallback(self):
        self.check('../../' + AGENT, 'docs/guides/wifi-agent.md', 'guides/wifi-agent.md',
                   GITHUB + 'blob/main/' + AGENT)
        self.check('deploy/', 'README.md', 'index.md', GITHUB + 'tree/main/deploy')
        self.check('go.mod?plain=1#L3', 'README.md', 'index.md', GITHUB + 'blob/main/go.mod?plain=1#L3')
        self.check('a%20b/../go.mod', 'README.md', 'index.md', GO_MOD)
        self.check(GO_MOD, 'README.md', 'index.md', GO_MOD)

    def test_excluded_pages_go_to_github(self):
        for path in ('docs/README.md', 'docs/api/openapi.yaml', 'docs/testing/investigations/README.md'):
            self.check(path, 'README.md', 'index.md', GITHUB + 'blob/main/' + path)

    def test_left_alone(self):
        for destination in ('https://example.com/x', '#local'):
            self.check(destination, 'README.md', 'index.md', destination)
        self.check('../../../outside.md', 'docs/api/api-overview.md', 'api/api-overview.md',
                   '../../../outside.md')

    def test_missing_target_warns(self):
        # The second is broken on GitHub, yet exists beside the mounted page on the site.
        for destination in (GITHUB + 'blob/main/docs/no-such-page.md', 'guides/sma-format.md', 'missing.md'):
            with self.assertLogs('mkdocs.hooks.site', 'WARNING'):
                self.check(destination, 'README.md', 'index.md', destination)


class RenderTest(unittest.TestCase):
    """Rewriting runs on link elements, so link syntax in code is never touched."""

    def render(self, text, source='README.md', served='index.md'):
        hooks._page.update(source=source, served=served)
        page = markdown.Markdown(extensions=[hooks.LinkExtension(), 'pymdownx.superfences'])
        return page.convert(text)

    def destinations(self, text, **page):
        return re.findall(r'(?:href|src)="([^"]*)"', self.render(text, **page))

    def test_links(self):
        self.assertEqual(self.destinations('[`sma`](docs/guides/sma-format.md) and `x` [c](CONTRIBUTING.md)'),
                         ['guides/sma-format.md', 'contributing.md'])
        self.assertEqual(self.destinations('[g][r]\n\n[r]: go.mod'), [GO_MOD])
        self.assertEqual(self.destinations('![f](../../go.mod)', source='docs/guides/wifi-agent.md',
                                           served='guides/wifi-agent.md'),
                         [GITHUB + 'raw/main/go.mod'])

    def test_code_is_literal(self):
        cases = [
            'see `[sma](docs/guides/sma-format.md)` here',
            'run `kubectl\npatch [g](go.mod)` here',
            '```sh\n[g](go.mod)\n```',
            'para\n\n    [g](go.mod)\n',
            '1. step\n\n    ```sh\n    [g](go.mod)\n    ```',
        ]
        for text in cases:
            html = self.render(text)
            # Highlighting splits the code into spans, so check the destination rather than the whole link.
            self.assertEqual(re.findall(r'href="([^"]*)"', html), [], text)
            self.assertNotIn('github.com', html, text)
            self.assertIn('go.mod' if 'go.mod' in text else 'docs/guides/sma-format.md', html, text)


class AnchorTest(unittest.TestCase):
    def test_repeated_headings_get_github_suffixes(self):
        page = markdown.Markdown(extensions=['toc'], extension_configs={'toc': {'slugify': slugify(case='lower')}})
        page.convert('## Confirmed decision\n\n## Confirmed decision\n\n## Confirmed decision\n\n## 18.2 Phase 1 - A')
        self.assertEqual([entry['id'] for entry in page.toc_tokens],
                         ['confirmed-decision', 'confirmed-decision-1', 'confirmed-decision-2', '182-phase-1---a'])


if __name__ == '__main__':
    unittest.main()
