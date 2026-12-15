package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go2drive/internal/release"
)

type prepareRunner struct {
	root    string
	version string
}

func runPrepare(args []string) error {
	fs := flag.NewFlagSet("prepare", flag.ContinueOnError)
	rootFlag := fs.String("root", ".", "repository root")
	versionFlag := fs.String("version", "", "release version (e.g. 0.2.0)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	version := strings.TrimSpace(*versionFlag)
	version = strings.TrimPrefix(version, "v")
	if version == "" {
		return fmt.Errorf("VERSION is required (e.g. wails3 task release:prepare VERSION=0.2.0)")
	}
	if err := release.ValidateVersion(version); err != nil {
		return err
	}

	root, err := filepath.Abs(*rootFlag)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	if top, err := runCaptureIn(root, "git", "rev-parse", "--show-toplevel"); err == nil {
		if trimmed := strings.TrimSpace(top); trimmed != "" {
			root = trimmed
		}
	}

	p := &prepareRunner{root: root, version: version}
	if err := p.run(); err != nil {
		return err
	}
	return nil
}

func (p *prepareRunner) run() error {
	tag := "v" + p.version

	step("1/15 Verificando worktree limpio y rama main")
	changes, err := worktreeChanges(p.root)
	if err != nil {
		return err
	}
	if strings.TrimSpace(changes) != "" {
		return fmt.Errorf("el worktree no está limpio; commiteá o guardá los cambios antes de release:prepare:\n%s", strings.TrimRight(changes, "\n"))
	}
	branch, err := runCaptureIn(p.root, "git", "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(branch) != "main" {
		return fmt.Errorf("release:prepare debe ejecutarse en la rama main (rama actual: %s)", strings.TrimSpace(branch))
	}

	step("2/15 Verificando que el tag %s no exista", tag)
	existingTag, err := runCaptureIn(p.root, "git", "tag", "--list", tag)
	if err != nil {
		return err
	}
	if strings.TrimSpace(existingTag) != "" {
		return fmt.Errorf("el tag %s ya existe; no se reutilizan versiones publicadas", tag)
	}

	step("3/15 Verificando versión %s en todos los metadatos", p.version)
	canonical, issues, err := release.CheckVersion(p.root, p.version)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		for _, issue := range issues {
			fmt.Fprintln(os.Stderr, "  -", issue.Error())
		}
		return fmt.Errorf("%d versión(es) de metadatos no coinciden con %s", len(issues), p.version)
	}
	fmt.Printf("  OK: %s (%d archivos)\n", canonical, release.CheckedFileCount)

	notesPath := filepath.Join(p.root, "release-notes", tag+".md")
	step("4/15 Verificando notas de release (%s)", filepath.ToSlash(filepath.Join("release-notes", tag+".md")))
	notes, err := os.ReadFile(notesPath)
	if err != nil {
		return fmt.Errorf("leé o creá %s con las notas de la versión: %w", notesPath, err)
	}
	if strings.TrimSpace(string(notes)) == "" {
		return fmt.Errorf("%s está vacío", notesPath)
	}
	if err := validateReleaseNotes(string(notes)); err != nil {
		return fmt.Errorf("%s: %w (ver RELEASING.md §2.2)", notesPath, err)
	}

	step("5/15 Construyendo frontend (frontend/dist para go:embed)")
	if _, err := p.stream("npm", "run", "build", "--prefix", "frontend"); err != nil {
		return err
	}

	step("6/15 Ejecutando go vet ./...")
	if _, err := p.stream("go", "vet", "./..."); err != nil {
		return err
	}

	step("7/15 Ejecutando go test ./...")
	if _, err := p.stream("go", "test", "./..."); err != nil {
		return err
	}

	step("8/15 Ejecutando govulncheck")
	if _, err := p.stream("go", "run", "golang.org/x/vuln/cmd/govulncheck@latest", "./..."); err != nil {
		return err
	}

	step("9/15 Regenerando y verificando frontend/bindings")
	if _, err := p.stream("wails3", "generate", "bindings", "-clean=true", "-ts", "-i"); err != nil {
		return err
	}
	changed, bindingDiff, err := bindingsChanged(p.root)
	if err != nil {
		return err
	}
	if changed {
		if bindingDiff != "" {
			fmt.Print(bindingDiff)
		}
		return fmt.Errorf("frontend/bindings cambió al regenerar; commiteá los bindings actualizados y reintentá:\n%s", strings.TrimRight(bindingDiff, "\n"))
	}

	step("10/15 Verificando credenciales OAuth")
	clientID, clientSecret := credentials(p.root)
	if clientID == "" || clientSecret == "" {
		return fmt.Errorf("faltan GO2DRIVE_CLIENT_ID y/o GO2DRIVE_CLIENT_SECRET (exportalos o definilos en .env)")
	}
	fmt.Println("  OK: credenciales OAuth presentes")

	step("11/15 Compilando con wails3 task build")
	buildOut, err := p.stream("wails3", "task", "build")
	if err != nil {
		return err
	}
	if !strings.Contains(buildOut, "Credenciales OAuth embebidas en el binario.") {
		return fmt.Errorf("el build no confirmó que las credenciales OAuth quedaron embebidas")
	}

	exePath := filepath.Join(p.root, "bin", "go2drive.exe")
	step("12/15 Ejecutando smoke tests sobre bin/go2drive.exe")
	if _, err := os.Stat(exePath); err != nil {
		return fmt.Errorf("no se encontró %s: %w", exePath, err)
	}
	versionOut, err := runCaptureIn(p.root, exePath, "--version")
	if err != nil {
		return err
	}
	if got := strings.TrimSpace(versionOut); got != p.version {
		return fmt.Errorf("bin/go2drive.exe --version devolvió %q, want %q", got, p.version)
	}
	selfTestOut, err := runCaptureIn(p.root, exePath, "--self-test")
	if err != nil {
		return err
	}
	if !strings.Contains(selfTestOut, "self-test ok") {
		return fmt.Errorf("bin/go2drive.exe --self-test devolvió una salida inesperada: %q", strings.TrimSpace(selfTestOut))
	}
	fmt.Printf("  OK: --version=%s, --self-test ok\n", p.version)

	step("13/15 Ejecutando E2E local del updater")
	if _, err := p.stream("go", "test", "-tags=e2e", "./internal/update", "-run", "TestE2ELocalUpdaterSwap", "-v", "-count=1"); err != nil {
		return err
	}

	step("14/15 Verificando que la validación no haya dejado cambios")
	finalChanges, err := worktreeChanges(p.root)
	if err != nil {
		return err
	}
	if strings.TrimSpace(finalChanges) != "" {
		return fmt.Errorf("la validación modificó archivos versionados; revisalos y commitealos antes de continuar:\n%s", strings.TrimRight(finalChanges, "\n"))
	}

	step("15/15 Checklist de publicación")
	fmt.Printf(`release:prepare OK para Go2Drive %[1]s.

Checklist (release:prepare no crea commits, tags ni publica):
  [x] version:check, go vet, go test, govulncheck, bindings, build, smoke tests y E2E local
  [ ] Revisar release-notes/%[2]s.md (incluye la línea Code signing policy)
  [ ] Crear el tag:       git tag -a %[2]s -m "Go2Drive %[1]s"
  [ ] Pushear el tag:     git push origin %[2]s
  [ ] Esperar el workflow "Release" (crea un Draft en GitHub Releases)
  [ ] Si SignPath está activo: aprobar la solicitud de firma en SignPath (timeout 1 h)
  [ ] Verificar el Draft: descargar go2drive-windows-amd64.exe, SHA256SUMS.txt y stable.json(.sig)
  [ ] Verificar Authenticode + timestamp: Get-AuthenticodeSignature .\go2drive-windows-amd64.exe
  [ ] Publicar manualmente el Draft en GitHub Releases
  [ ] Probar descarga manual y auto-update en Windows 11 con Smart App Control activo
  [ ] Actualizar https://bramarcor.github.io/Go2Drive/ si cambió la información pública
  [ ] Tras la primera release firmada: actualizar el estado en README, sitio y políticas

Nota: release:prepare compila un binario local SIN firma Authenticode (preflight). La firma con
SignPath Foundation la aplica el workflow de GitHub Actions antes de hashear y manifestar cuando
SIGNPATH_API_TOKEN y SIGNPATH_ORGANIZATION_ID están cargados (ver .signpath/README.md); las notas
de release deben reflejar el estado real de la firma (pendiente o activa).
`, p.version, tag)
	return nil
}

const (
	codeSigningPolicyPhrase = "Free code signing provided by SignPath.io, certificate by SignPath Foundation"
	codeSigningPolicyURL    = "https://bramarcor.github.io/Go2Drive/code-signing.html"
)

// validateReleaseNotes exige la atribución de firma que SignPath Foundation
// pide mostrar en las páginas de descarga/release.
func validateReleaseNotes(notes string) error {
	if !strings.Contains(notes, "Code signing policy") {
		return fmt.Errorf("faltó la línea 'Code signing policy'")
	}
	if !strings.Contains(notes, codeSigningPolicyPhrase) {
		return fmt.Errorf("faltó la frase %q", codeSigningPolicyPhrase)
	}
	if !strings.Contains(notes, codeSigningPolicyURL) {
		return fmt.Errorf("faltó el enlace a %s", codeSigningPolicyURL)
	}
	return nil
}

func step(format string, args ...any) {
	fmt.Printf("\n==> "+format+"\n", args...)
}

func (p *prepareRunner) stream(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = p.root
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = io.MultiWriter(os.Stdout, &outBuf)
	cmd.Stderr = io.MultiWriter(os.Stderr, &errBuf)
	if err := cmd.Run(); err != nil {
		return outBuf.String() + errBuf.String(), commandError(name, args, err, errBuf.String())
	}
	return outBuf.String() + errBuf.String(), nil
}

func runCaptureIn(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return outBuf.String(), commandError(name, args, err, errBuf.String())
	}
	return outBuf.String(), nil
}

func gitDiffQuiet(root string, args ...string) (bool, error) {
	cmd := exec.Command("git", append([]string{"diff", "--quiet"}, args...)...)
	cmd.Dir = root
	err := cmd.Run()
	if err == nil {
		return false, nil
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return true, nil
	}
	return false, fmt.Errorf("git diff --quiet: %w", err)
}

func worktreeChanges(root string) (string, error) {
	changed, err := gitDiffQuiet(root, "HEAD", "--")
	if err != nil {
		return "", err
	}
	if changed {
		out, _ := runCaptureIn(root, "git", "diff", "--name-status", "HEAD", "--")
		return out, nil
	}
	untracked, err := runCaptureIn(root, "git", "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	return untracked, nil
}

func bindingsChanged(root string) (bool, string, error) {
	changed, err := gitDiffQuiet(root, "--", "frontend/bindings")
	if err != nil {
		return false, "", err
	}
	if changed {
		diff, _ := runCaptureIn(root, "git", "diff", "--", "frontend/bindings")
		return true, diff, nil
	}
	untracked, err := runCaptureIn(root, "git", "ls-files", "--others", "--exclude-standard", "--", "frontend/bindings")
	if err != nil {
		return false, "", err
	}
	if strings.TrimSpace(untracked) != "" {
		return true, untracked, nil
	}
	return false, "", nil
}

func commandError(name string, args []string, err error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	if msg == "" {
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, msg)
}

func credentials(root string) (string, string) {
	id := os.Getenv("GO2DRIVE_CLIENT_ID")
	secret := os.Getenv("GO2DRIVE_CLIENT_SECRET")
	if id != "" && secret != "" {
		return id, secret
	}
	dotenv := readDotenv(filepath.Join(root, ".env"))
	if id == "" {
		id = dotenv["GO2DRIVE_CLIENT_ID"]
	}
	if secret == "" {
		secret = dotenv["GO2DRIVE_CLIENT_SECRET"]
	}
	return id, secret
}

func readDotenv(path string) map[string]string {
	values := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return values
	}
	text := strings.TrimPrefix(string(data), "\uFEFF")
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		if key != "" {
			values[key] = value
		}
	}
	return values
}
