{
  description = "yosegi - Niconico Jikkyo Kakolog API compatible multi-channel comment merge server";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      supportedSystems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = nixpkgs.lib.genAttrs supportedSystems;
      pkgsFor = system: nixpkgs.legacyPackages.${system};
    in
    {
      packages = forAllSystems (system:
        let
          pkgs = pkgsFor system;
        in
        {
          yosegi = pkgs.callPackage ./nix/package.nix { };
          default = self.packages.${system}.yosegi;
        }
      );

      devShells = forAllSystems (system:
        let
          pkgs = pkgsFor system;
        in
        {
          default = pkgs.mkShell {
            packages = with pkgs; [
              go
              gopls
              gotools
              golangci-lint
              curl
              jq
            ];
            shellHook = ''
              export CGO_ENABLED=0
            '';
          };
        }
      );

      nixosModules = {
        yosegi = import ./nix/module.nix { inherit self; };
        default = self.nixosModules.yosegi;
      };

      checks = forAllSystems (system:
        let
          pkgs = pkgsFor system;
        in
        {
          package = self.packages.${system}.yosegi;
        } // pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          nixos-module-eval =
            let
              eval = pkgs.nixos {
                imports = [ self.nixosModules.yosegi ];
                services.yosegi = {
                  enable = true;
                  listenAddress = "127.0.0.1:18080";
                  extraGroups = [ "dtv" ];
                  settings = {
                    merge = {
                      broadcast_scope = "include_first_run";
                    };
                    recording = {
                      dirs = [ "/mnt/tv-record-transcode" ];
                    };
                  };
                };
                system.stateVersion = "25.05";
              };
            in
            pkgs.runCommand "yosegi-nixos-module-eval" { } ''
              test -n "${eval.config.systemd.services.yosegi.serviceConfig.ExecStart}"
              echo "ok" > "$out"
            '';
        }
      );
    };
}
