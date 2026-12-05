import json
import sys
import tarfile
from pathlib import Path


def verify(archive):
    sources = Path(__file__).resolve().parents[1] / "web/tests"
    expected = {
        f"profile/{name}": (sources / name).read_bytes()
        for name in ("smoke-lists.mjs", "staging-profile.mjs")
    }
    with tarfile.open(archive, "r:") as image:
        manifests = json.load(image.extractfile("manifest.json"))
        if len(manifests) != 1 or len(manifests[0]["Layers"]) != 1:
            raise ValueError("expected one image and one scratch layer")
        with tarfile.open(fileobj=image.extractfile(manifests[0]["Layers"][0]), mode="r|*") as layer:
            seen = set()
            for entry in layer:
                name = entry.name.removeprefix("./")
                if name == "profile" and entry.isdir() and name not in seen:
                    seen.add(name)
                    continue
                content = expected.get(name)
                if name in seen or content is None or not entry.isfile() or entry.size != len(content):
                    raise ValueError("unexpected staging profile entry")
                if layer.extractfile(entry).read() != content:
                    raise ValueError("staging profile bytes differ from the checkout")
                seen.add(name)
            if not expected.keys() <= seen:
                raise ValueError("staging profile module missing")


if __name__ == "__main__":
    verify(sys.argv[1])
