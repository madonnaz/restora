"""Check the self-contained Pages directory and its source examples."""
from html import unescape
from html.parser import HTMLParser
from pathlib import Path
import re
from urllib.parse import urlsplit
from xml.etree import ElementTree

site = Path(__file__).resolve().parent / "public"
repo = site.parent.parent


class Page(HTMLParser):
    def __init__(self, path):
        super().__init__()
        self.ids = set()
        self.links = []
        self.feed(path.read_text())
        self.close()

    def handle_starttag(self, tag, attrs):
        for key, value in attrs:
            if key == "id":
                assert value not in self.ids, f"Duplicate ID {value}"
                self.ids.add(value)
            if key in ("href", "src"):
                self.links.append(value)


pages = {path.name: Page(path) for path in site.glob("*.html")}
for name, page in pages.items():
    for link in page.links:
        url = urlsplit(link)
        if url.scheme == "https" and url.netloc == "github.com":
            continue
        target = url.path or name
        assert (site / target).is_file() and (site / target).parent == site, link
        if url.fragment:
            assert url.fragment in pages[target].ids, link

for path in site.glob("*.svg"):
    ElementTree.parse(path)
for font in re.findall(r'url\(["\']?([^"\')]+)', (site / "style.css").read_text()):
    assert (site / font).is_file(), font

script = (site / "app.js").read_text()
for engine in ("postgres", "percona"):
    policy = (repo / "examples" / f"existing-{engine}.yaml").read_text()
    assert policy in script, f"Update {engine} example"
cloud = (repo / "examples/existing-percona.yaml").read_text().replace(
    "*-full_backup", "*.md5"
).replace("format: xbstream", "format: xbcloud")
assert cloud in script, "Update xbcloud example"
storage = (repo / "examples/storage-readonly.yaml").read_text().strip()
assert storage in unescape((site / "docs.html").read_text()), "Update storage example"
assert (repo / "assets/restora.png").read_bytes() == (site / "restora.png").read_bytes()
print("Site links, assets and manifests verified.")
