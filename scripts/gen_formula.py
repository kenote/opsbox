#!/usr/bin/env python3
"""Generate Formula/opsbox.rb from a release checksums.txt file.

Usage: gen_formula.py <tag-or-version> <checksums.txt> [output-path]
"""
import pathlib
import sys

tag = sys.argv[1]
version = tag.lstrip("v")
checksums = pathlib.Path(sys.argv[2])
out_path = pathlib.Path(sys.argv[3]) if len(sys.argv) > 3 else pathlib.Path("Formula/opsbox.rb")

sha = {}
for line in checksums.read_text().splitlines():
    parts = line.split()
    if len(parts) == 2:
        sha[parts[1]] = parts[0]


def digest(os_name: str, arch: str) -> str:
    name = f"opsbox_v{version}_{os_name}_{arch}.tar.gz"
    if name not in sha:
        raise SystemExit(f"missing checksum for {name}")
    return sha[name]


formula = f'''class Opsbox < Formula
  desc "Local ops console for managing VPS hosts, apps, sites, files and firewalls"
  homepage "https://github.com/kenote/opsbox"
  version "{version}"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{{version}}/opsbox_v#{{version}}_darwin_arm64.tar.gz"
      sha256 "{digest('darwin', 'arm64')}"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{{version}}/opsbox_v#{{version}}_darwin_amd64.tar.gz"
      sha256 "{digest('darwin', 'amd64')}"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{{version}}/opsbox_v#{{version}}_linux_arm64.tar.gz"
      sha256 "{digest('linux', 'arm64')}"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{{version}}/opsbox_v#{{version}}_linux_amd64.tar.gz"
      sha256 "{digest('linux', 'amd64')}"
    end
  end

  def install
    bin.install "opsbox"
    bin.install "opsboxctl"
  end

  test do
    assert_match "Usage of", shell_output("#{{bin}}/opsbox -h 2>&1")
  end
end
'''
out_path.write_text(formula)
print(f"wrote {out_path} for v{version}")
