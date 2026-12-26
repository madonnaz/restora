"""Check the self-contained Pages directory and its source examples."""
from html import unescape
from html.parser import HTMLParser
from pathlib import Path
import json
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


base = "https://madonnaz.github.io/restora/"
pages = {path.name: Page(path) for path in site.glob("*.html")}
for name, page in pages.items():
    for link in page.links:
        url = urlsplit(link)
        if url.scheme == "https" and url.netloc == "github.com":
            continue
        if link.startswith(base):
            url = urlsplit(link[len(base):] or "index.html")
        assert not url.scheme and not url.netloc, link
        target = url.path or name
        assert (site / target).is_file() and (site / target).parent == site, link
        if url.fragment:
            assert url.fragment in pages[target].ids, link

# Check public URLs against the project subpath, even in an offline checkout.
for name in ("index.html", "docs.html"):
    canonical = base if name == "index.html" else base + name
    assert f'rel="canonical" href="{canonical}"' in (site / name).read_text()
    assert "llms.txt" in pages[name].links

schema = json.loads((site / "index.html").read_text().split('type="application/ld+json">', 1)[1].split("</script>", 1)[0])
assert schema["url"] == base and schema["codeRepository"] == "https://github.com/madonnaz/restora"
urls = {loc.text for loc in ElementTree.parse(site / "sitemap.xml").iterfind(".//{*}loc")}
assert urls == {base, base + "docs.html", base + "agents.md"}
raw = "https://raw.githubusercontent.com/madonnaz/restora/"
for doc in ("llms.txt", "agents.md"):
    for link in re.findall(r'\]\(([^)]+)\)', (site / doc).read_text()):
        if link.startswith(base):
            url = urlsplit(link[len(base):])
            assert (site / url.path).is_file(), link
            if url.fragment:
                assert url.fragment in pages[url.path].ids, link
        elif link.startswith(raw):
            ref, path = link[len(raw):].split("/", 1)
            assert ref in ("main", "v0.2.0") and (repo / path).is_file(), link
        else:
            assert link == schema["codeRepository"] + "/releases", link

for path in site.glob("*.svg"):
    ElementTree.parse(path)
for font in re.findall(r'url\(["\']?([^"\')]+)', (site / "style.css").read_text()):
    assert (site / font).is_file(), font

script = (site / "app.js").read_text()
# The demo replays a fixed set of synthetic CLI exports. Check that the
# selector, timing summary, guide links and offline reports stay in sync.
index = (site / "index.html").read_text()
for key, outcome in {
    "recent": "Succeeded",
    "stale": "DataTooOld",
    "future": "DataInFuture",
    "extension": "MissingExtension",
    "role": "MissingRole",
}.items():
    name = f"report-{key}.html"
    assert name in pages["docs.html"].links, name
    assert f'<option value="{key}">' in index, key
    report = (site / name).read_text()
    assert f"s3://backups/{key}.sql.gz" in report and outcome in report, key
    assert not pages[name].links and "<script" not in report.lower(), name
    case = script.split(f"    {key}: {{", 1)[1].split("}", 1)[0]
    total = re.search(r"<code>Total (\d+ms)</code>", report)[1]
    assert f'total: "{total}"' in case, key
    doc = json.loads((site / f"report-{key}.json").read_text())
    assert doc["kind"] == "RestoraVerificationReport" and doc["schemaVersion"] == 1
    assert doc["location"] == f"s3://backups/{key}.sql.gz" and doc["duration"] == total
    assert doc["age"] == "0s" and doc["checksum"] == "Computed only"
    assert doc["phase"] == ("Succeeded" if key == "recent" else "Failed")
    if key in ("extension", "role"):
        assert doc["reason"] == outcome and f'restore: "{doc["restore"]}"' in case
    elif key != "recent":
        assert doc["results"][0]["reason"] == outcome
    if key != "recent":
        assert f'reason: "{outcome}"' in case, key

for engine in ("postgres", "percona", "mysql"):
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
