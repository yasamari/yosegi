{ lib, buildGoModule }:

buildGoModule {
  pname = "yosegi";
  version = "0.1.0";

  src = lib.cleanSourceWith {
    src = ../.;
    filter = path: type:
      let
        baseName = baseNameOf path;
      in
      !(baseName == "result" || lib.hasPrefix "result-" baseName || baseName == ".git" || baseName == "nix");
  };

  vendorHash = "sha256-lqcFTL/XRatg6w4D0dCVdSzhHGp0bZbeqturn0WHRKU=";

  env.CGO_ENABLED = 0;

  subPackages = [ "cmd/yosegi" ];

  ldflags = [
    "-s"
    "-w"
  ];

  meta = with lib; {
    description = "Niconico Jikkyo Kakolog API compatible multi-channel comment merge server";
    homepage = "https://github.com/yasamari/yosegi";
    license = licenses.mit;
    mainProgram = "yosegi";
  };
}
