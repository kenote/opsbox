class Opsbox < Formula
  desc "Local ops console for managing VPS hosts, apps, sites, files and firewalls"
  homepage "https://github.com/kenote/opsbox"
  version "0.10.17"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_arm64.tar.gz"
      sha256 "00ff1c2b5951d4a30b33cd981af41c3a3b918a0fe22a615d13d9946ac13c9413"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_amd64.tar.gz"
      sha256 "9eda23ba4e8408c7b3e0e0aee1f847470df127f173e0694df7bc77f624b66b35"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_arm64.tar.gz"
      sha256 "33b5c83b5582822e254a9e5f5aca00d63f5c2d07dd0d84f1ea9a0c33967b54e6"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_amd64.tar.gz"
      sha256 "5491d938a890cff25dd6f33da49d61fb23c2454ee1be04d11b99d77947a53cbb"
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
