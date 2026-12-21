{ config, lib, pkgs, ... }:
let
  cfg = config.services.lana;
in
{
  options.services.lana = {
    enable = lib.mkEnableOption "Lana daemon user service";

    user = lib.mkOption {
      type = lib.types.str;
      description = "User account under which the Lana systemd user service runs.";
    };

    package = lib.mkOption {
      type = lib.types.package;
      defaultText = lib.literalExpression "lana.packages.${pkgs.system}.lana";
      description = "The Lana package to install and run.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Open the LAN peer listener port (18301/tcp) and mDNS (5353/udp) for home-network linking.";
    };

    lanPort = lib.mkOption {
      type = lib.types.port;
      default = 18301;
      description = "TCP port of the Lana home-network peer listener.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];

    systemd.user.services.lana = {
      description = "Lana daemon";
      after = [ "network-online.target" ];
      wantedBy = [ "default.target" ];
      unitConfig = {
        ConditionUser = cfg.user;
      };
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/lana daemon";
        Restart = "on-failure";
        RestartSec = 5;
      };
    };

    networking.firewall = lib.mkIf cfg.openFirewall {
      allowedTCPPorts = [ cfg.lanPort ];
      allowedUDPPorts = [ 5353 ];
    };
  };
}
