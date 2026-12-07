{
  description = "Search Nix packages and options and launch pinned package shells";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";
  # Nixpkgs 26.11 dropped Intel macOS; retain the last supported branch there.
  inputs.nixpkgs-intel-darwin.url = "github:NixOS/nixpkgs/nixpkgs-26.05-darwin";

  outputs = { self, nixpkgs, nixpkgs-intel-darwin }:
    let
      version = "0.1.0";
      eachSystem = nixpkgs.lib.genAttrs [
        "aarch64-darwin" "x86_64-darwin" "aarch64-linux" "x86_64-linux"
      ];
    in {
      packages = eachSystem (system: let
        pkgs = (if system == "x86_64-darwin" then nixpkgs-intel-darwin else nixpkgs).legacyPackages.${system};
        np = pkgs.buildGoModule {
          pname = "np";
          inherit version;
          src = pkgs.lib.fileset.toSource {
            root = ./.;
            fileset = pkgs.lib.fileset.unions [ ./cmd ./internal ./go.mod ./go.sum ];
          };
          vendorHash = "sha256-LyfFancaEERmH16KNN+XjVQGzL5RqfOWanj5ydQhBc0=";
          subPackages = [ "cmd/np" ];
          env.CGO_ENABLED = 0;
          ldflags = [ "-s" "-w" "-X main.version=${version}" ];
          # Keep the user's Nix installation and configuration on PATH.
          meta = {
            description = "Terminal search for Nix packages and options";
            mainProgram = "np";
          };
        };
      in { inherit np; default = np; });

      apps = eachSystem (system: let
        np = {
          type = "app";
          meta.description = "Terminal search for Nix packages and options";
          program = "${self.packages.${system}.np}/bin/np";
        };
      in { inherit np; default = np; });
    };
}
