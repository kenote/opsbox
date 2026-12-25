class Opsbox < Formula
  desc "Local ops console for managing VPS hosts, apps, sites, files and firewalls"
  homepage "https://github.com/kenote/opsbox"
  version "0.10.10"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_arm64.tar.gz"
      sha256 "1b7dce1d9292ae6e8d9db63ba559890736e871669db424dec4548c7f9a7b3c49"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_darwin_amd64.tar.gz"
      sha256 "a85ff714a9364911baf73bb617e050a6d22b780efb9e6babeccb8092cc5c4516"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_arm64.tar.gz"
      sha256 "6ea18763eae14074d998f548c241d028a51665f8f5a815097da04f3cc1a0eb2d"
    end
    on_intel do
      url "https://github.com/kenote/opsbox/releases/download/v#{version}/opsbox_v#{version}_linux_amd64.tar.gz"
      sha256 "9f53578977159e073050daf7c5e0437a3cea101ee2951168dff1131756a8ef05"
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
