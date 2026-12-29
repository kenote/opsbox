class Opsbox < Formula
  desc "Local ops console for managing VPS hosts, apps, sites, files and firewalls"
  homepage "https://github.com/kenote/opsbox"
  version "0.10.13"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_arm64.tar.gz"
      sha256 "f68b1f28816d8b536fd619adb55da8704c32711e8460c2f153b3f145835520fb"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_amd64.tar.gz"
      sha256 "5c7deb1c7c6bbb24ac5466b187c4e3c254b4583cf8fba9a5a2a4d9e48a11f163"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_arm64.tar.gz"
      sha256 "fc3e1a99908b8d5de18a8baba44b658c6e81b30a8de1fc0a9d49b82f7e438b42"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_amd64.tar.gz"
      sha256 "d66e118ac67a0f73714df8149e8e25a9a47d16cfa4008039c1f9c4db5eee9220"
    end
  end

  def install
    bin.install "opsbox"
    bin.install "opsboxctl"
  end

  test do
    assert_match "Usage of", shell_output("#{bin}/opsbox -h 2>&1")
  end
end
