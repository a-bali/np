{ pkgs, ... }:
{
  languages.go.enable = true;
  packages = [ pkgs.git ];

  scripts.np-run.exec = ''exec go run ./cmd/np "$@"'';
  scripts.np-fmt.exec = ''exec go fmt ./...'';
  scripts.np-test.exec = ''exec go test ./...'';
  enterTest = ''
    go vet ./...
    go test ./...
  '';
}
