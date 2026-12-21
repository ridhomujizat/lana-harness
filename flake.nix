{
  description = "lana-harness development shell and package";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs = { self, nixpkgs }:
    let
      systems = [ "aarch64-darwin" "x86_64-darwin" "x86_64-linux" "aarch64-linux" ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = nixpkgs.lib.removeSuffix "\n" (builtins.readFile ./VERSION);
    in {
      packages = forAllSystems (pkgs:
        let
          lana = pkgs.buildGoModule {
            pname = "lana";
            inherit version;
            src = ./.;
            subPackages = [ "cmd/lana" ];
            env.CGO_ENABLED = "0";
            ldflags = [
              "-s"
              "-w"
              "-X main.version=${version}"
              "-X main.commit=${self.shortRev or "dev"}"
            ];
            # Re-pin with `nix build path:.#lana` if go.mod/go.sum change.
            vendorHash = nixpkgs.lib.fakeHash;
          };
        in {
          inherit lana;
          default = lana;
        });

      nixosModules.lana = { pkgs, ... }: {
        imports = [ ./nix/module.nix ];
        services.lana.package = nixpkgs.lib.mkDefault self.packages.${pkgs.stdenv.hostPlatform.system}.lana;
      };

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            golangci-lint
            sqlite
            nodejs_22
            gnumake
            git
            github-mcp-server
          ];
          GOTOOLCHAIN = "local";
          CGO_ENABLED = "0";
        };
      });
    };
}
