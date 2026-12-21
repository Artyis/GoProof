class Goproof < Formula
  desc "Find Go panics, overflows and contract violations with Z3"
  homepage "https://github.com/Artyis/GoProof"
  url "https://github.com/Artyis/GoProof.git", tag: "v0.3.0"
  version "0.3.0"

  depends_on "go"
  depends_on "z3"

  def install
    system "go", "build", *std_go_args, "."
  end

  test do
    assert_match "solver ok", shell_output("#{bin}/goproof doctor")
  end
end
