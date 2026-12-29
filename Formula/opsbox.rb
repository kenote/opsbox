class Opsbox < Formula
  desc "Local ops console for managing VPS hosts, apps, sites, files and firewalls"
  homepage "https://github.com/kenote/opsbox"
  version "0.10.14"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_arm64.tar.gz"
      sha256 "56862eebc58c154037c69326a0cffde1ab6969e837022b8873dfa1d24396ade7"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_amd64.tar.gz"
      sha256 "3f6c618963397b326eb325cc4d8e0132f1f56e55caaab5c3c8118db0d9456ff2"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_arm64.tar.gz"
      sha256 "f1c2ba351059cbbe147aac8faedd2df1e5a502b0527df797399c84a4e1dcad2a"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_amd64.tar.gz"
      sha256 "72c3d93e797a6311071cbff3c7d2dce74ea31cd6944a9fdd53f95e7be30b3f49"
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
