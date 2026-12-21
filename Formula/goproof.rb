class Goproof < Formula
  desc "Find Go panics, overflows and contract violations with Z3"
  homepage "https://github.com/Artyis/GoProof"
  version "0.3.0"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/Artyis/GoProof/releases/download/v0.3.0/goproof-0.3.0-darwin-arm64-portable.tar.gz"
      sha256 "0e5e85792e8e77d3acb4440d9082c5c93a1ba65977304cf46344dc0353b78c9b"
    else
      url "https://github.com/Artyis/GoProof/releases/download/v0.3.0/goproof-0.3.0-darwin-amd64-portable.tar.gz"
      sha256 "d2b32e62e0ec4638823b770d270e88348faede11afaccb0a599ecb0598d5f6d0"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/Artyis/GoProof/releases/download/v0.3.0/goproof-0.3.0-linux-arm64-portable.tar.gz"
      sha256 "d5fd53c96d13906a845163cce484b6197901d0da5c05dab31d9b5775180b7dbc"
    else
      url "https://github.com/Artyis/GoProof/releases/download/v0.3.0/goproof-0.3.0-linux-amd64-portable.tar.gz"
      sha256 "0a0732d6a34c03456422f86007f4ad7612ec9f76d190762072132ad26e4d8fc7"
    end
  end

  depends_on "go"

  def install
    libexec.install "goproof", "libexec", "licenses", "LICENSE"
    bin.write_exec_script libexec/"goproof"
  end

  test do
    assert_match "solver ok", shell_output("#{bin}/goproof doctor")
  end
end
