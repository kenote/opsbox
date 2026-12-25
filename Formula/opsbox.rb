class Opsbox < Formula
  desc "Local ops console for managing VPS hosts, apps, sites, files and firewalls"
  homepage "https://github.com/kenote/opsbox"
  version "0.10.9"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_arm64.tar.gz"
      sha256 "1d31ab1ef798c3729f2779572477db694738032246923c3c5ab1451c713340d5"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_amd64.tar.gz"
      sha256 "2949f2c001f03d1e89e17ff868cc6961b964173c0d08b0dde52a0326c15d4a83"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_arm64.tar.gz"
      sha256 "ad064f4332226c9316a883bff8a5c78596820188f44fa503a941e5bc214cb3da"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_amd64.tar.gz"
      sha256 "8e1facdf7cd7f26cf63ca9b7c3bccbd3de86c398fc74b0d4e896a51ad9d164f1"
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
