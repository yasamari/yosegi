{ self }:
{ config, lib, pkgs, ... }:

let
  cfg = config.services.yosegi;
  format = pkgs.formats.toml { };

  mergedSettings = lib.recursiveUpdate
    {
      server = {
        listen_address = cfg.listenAddress;
      };
      cache = {
        path = "/var/cache/yosegi/cache.bolt";
      };
    }
    cfg.settings;

  configFile = format.generate "yosegi.toml" mergedSettings;
  recordingDirs = lib.attrByPath [ "recording" "dirs" ] [ ] cfg.settings;
in
{
  options.services.yosegi = {
    enable = lib.mkEnableOption "yosegi Niconico Jikkyo Kakolog merge proxy server";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.yosegi;
      defaultText = lib.literalExpression "inputs.yosegi.packages.\${pkgs.stdenv.hostPlatform.system}.yosegi";
      description = "The yosegi package to use.";
    };

    listenAddress = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1:8080";
      example = "0.0.0.0:8080";
      description = "Address and port for yosegi to listen on.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Whether to open the TCP port specified in listenAddress in the firewall.";
    };

    extraGroups = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "dtv" ];
      description = "Supplementary groups for the yosegi service (e.g. to read recording chapter files).";
    };

    settings = lib.mkOption {
      type = format.type;
      default = { };
      example = lib.literalExpression ''
        {
          upstream = {
            base_url = "https://jikkyo.tsukumijima.net";
          };
          syobocal = {
            base_url = "https://cal.syoboi.jp";
          };
          merge = {
            enabled = true;
            broadcast_scope = "include_first_run";
            max_source_broadcasts = 4;
          };
        }
      '';
      description = ''
        Configuration written to yosegi's TOML config file.
        See yosegi documentation for available fields.
      '';
    };
  };

  config = lib.mkIf cfg.enable (
    let
      portMatch = builtins.match ".*:([0-9]+)$" cfg.listenAddress;
      listenPort = if portMatch != null then lib.toInt (builtins.head portMatch) else null;
    in
    {
      assertions = [
        {
          assertion = !cfg.openFirewall || listenPort != null;
          message = "services.yosegi.openFirewall requires services.yosegi.listenAddress to end with :<port>.";
        }
      ];

      networking.firewall.allowedTCPPorts = lib.mkIf (cfg.openFirewall && listenPort != null) [ listenPort ];

      systemd.services.yosegi = {
        description = "yosegi Niconico Jikkyo Kakolog API merge server";
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        wantedBy = [ "multi-user.target" ];

        serviceConfig = {
          ExecStart = "${lib.getExe cfg.package} -config ${configFile}";
          Restart = "on-failure";
          RestartSec = "5s";

          DynamicUser = true;
          SupplementaryGroups = cfg.extraGroups;
          CacheDirectory = "yosegi";
          CacheDirectoryMode = "0750";
          ReadOnlyPaths = map (d: "-${d}") recordingDirs;

          # Hardening
          CapabilityBoundingSet = "";
          AmbientCapabilities = "";
          NoNewPrivileges = true;
          PrivateTmp = true;
          PrivateDevices = true;
          ProtectSystem = "strict";
          ProtectHome = true;
          ProtectKernelTunables = true;
          ProtectKernelModules = true;
          ProtectControlGroups = true;
          RestrictAddressFamilies = [ "AF_INET" "AF_INET6" "AF_UNIX" ];
          RestrictNamespaces = true;
          RestrictRealtime = true;
          RestrictSUIDSGID = true;
          LockPersonality = true;
          MemoryDenyWriteExecute = true;
          SystemCallArchitectures = "native";
        };
      };
    }
  );
}
