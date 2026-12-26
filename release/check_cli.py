"""Verify CLI archive contents without extracting or executing target binaries."""

import sys
import tarfile
import zipfile
from pathlib import Path


def check(path, windows):
    binary = "restora.exe" if windows else "restora"
    expected = sorted([binary, "LICENSE", "README.md"])
    if windows:
        with zipfile.ZipFile(path) as archive:
            if sorted(archive.namelist()) != expected or archive.testzip() is not None:
                raise ValueError(f"{path}: unexpected or corrupt entries")
            for entry in archive.infolist():
                if entry.extra or not entry.file_size:
                    raise ValueError(f"{path}: extra metadata or empty file in {entry.filename}")
    else:
        with tarfile.open(path, "r:gz") as archive:
            if sorted(archive.getnames()) != expected:
                raise ValueError(f"{path}: unexpected entries")
            for entry in archive:
                if not entry.isfile() or not entry.size or entry.pax_headers:
                    raise ValueError(f"{path}: invalid file or extra metadata in {entry.name}")
                if entry.uid or entry.gid or entry.uname not in ("", "root") or entry.gname not in ("", "root"):
                    raise ValueError(f"{path}: unexpected owner in {entry.name}")
            if not archive.getmember(binary).mode & 0o111:
                raise ValueError(f"{path}: CLI is not executable")


if __name__ == "__main__":
    version = sys.argv[1]
    for system in ("darwin", "linux", "windows"):
        for arch in ("amd64", "arm64"):
            suffix = "zip" if system == "windows" else "tar.gz"
            name = f"restora_{version}_{system}_{arch}.{suffix}"
            check(Path("bin/dist") / version / name, system == "windows")
