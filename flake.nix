{
  description = "Validator reward claimer and restaker for SOVR, with authz signing and Prometheus metrics";

  inputs.nixpkgs.url = "https://channels.nixos.org/nixos-unstable/nixexprs.tar.zst";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
    in
    {
      packages = forAllSystems (system: rec {
        sovr-harvest = nixpkgs.legacyPackages.${system}.callPackage ./nix/package.nix {
          version = self.shortRev or self.dirtyShortRev or "dev";
        };
        default = sovr-harvest;
        docker = nixpkgs.legacyPackages.${system}.callPackage ./nix/docker.nix {
          inherit sovr-harvest;
        };
      });

      nixosModules.default = import ./nix/module.nix self;
      nixosModules.sovr-harvest = self.nixosModules.default;

      checks = forAllSystems (system: {
        # buildGoModule runs `go test ./...`.
        package = self.packages.${system}.default;
        # Evaluates the module and renders its config file.
        module =
          (nixpkgs.lib.nixosSystem {
            inherit system;
            modules = [
              self.nixosModules.default
              {
                boot.isContainer = true;
                system.stateVersion = "26.05";
                services.sovr-harvest = {
                  enable = true;
                  tokenFile = "/run/secrets/op-service-account-token";
                  settings.validator = [
                    {
                      operator_address = "sovrvaloper1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqpwmje0";
                      mnemonic_ref = "op://vault/item/mnemonic";
                    }
                  ];
                };
              }
            ];
          }).config.systemd.units."sovr-harvest.service".unit;
        # The Nix files must use the same names as the Go code.
        names = nixpkgs.legacyPackages.${system}.runCommand "sovr-harvest-names" { } ''
          # get FILE PATTERN prints the one value that PATTERN finds in FILE.
          get() {
            v=$(sed -n "s|$2|\1|p" "$1")
            [ -n "$v" ] || { echo "no match for $2 in $1" >&2; exit 1; }
            echo "$v"
          }
          # need FILE TEXT fails if FILE does not contain TEXT.
          need() {
            grep -qF -- "$2" "$1" || { echo "$1 does not contain $2" >&2; exit 1; }
          }
          port=$(get ${./internal/config/config.go} '.*Listen: *"127\.0\.0\.1:\([0-9]*\)".*')
          dir=$(get ${./cmd/sovr-harvest/main.go} '.*fs.String("config", "/\(.*\)/config\.toml".*')
          token=$(get ${./internal/secret/secret.go} '^const credentialName = "\(.*\)"')
          secrets=$(get ${./internal/secret/secret.go} '^const secretsFileCredentialName = "\(.*\)"')
          need ${./nix/docker.nix} "ExposedPorts.\"$port/tcp\""
          need ${./nix/docker.nix} "$dir"
          need ${./nix/module.nix} "\"$token:"
          need ${./nix/module.nix} "\"$secrets:"
          need ${./nix/module.nix} "/sovr-harvest.service/$secrets\""
          touch $out
        '';
        # Checks and unit-tests the example alert rules.
        alerts =
          nixpkgs.legacyPackages.${system}.runCommand "sovr-harvest-alerts"
            { nativeBuildInputs = [ nixpkgs.legacyPackages.${system}.prometheus.cli ]; }
            ''
              cd ${./examples}
              promtool check rules alerts.yml
              promtool test rules alerts_test.yml
              touch $out
            '';
        # Tests the scripts of the vendorHash workflow against a local remote.
        vendor-hash =
          nixpkgs.legacyPackages.${system}.runCommand "sovr-harvest-vendor-hash"
            {
              nativeBuildInputs = [
                nixpkgs.legacyPackages.${system}.git
                nixpkgs.legacyPackages.${system}.yq-go
              ];
            }
            ''
              cd ${./.}
              bash scripts/test-vendor-hash.sh
              touch $out
            '';
      });

      devShells = forAllSystems (system: {
        default = nixpkgs.legacyPackages.${system}.mkShell {
          packages = with nixpkgs.legacyPackages.${system}; [
            go
            gopls
            govulncheck
            jq
            grpcurl
          ];
          CGO_ENABLED = 0;
        };
      });
    };
}
