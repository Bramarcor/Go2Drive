package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go2drive/internal/release"
	"go2drive/internal/update"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "version-check":
		err = runVersionCheck(os.Args[2:])
	case "manifest":
		err = runManifest(os.Args[2:])
	case "prepare":
		err = runPrepare(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		usage()
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release-tool:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: release-tool <version-check|manifest|prepare> [flags]")
}

func runVersionCheck(args []string) error {
	fs := flag.NewFlagSet("version-check", flag.ContinueOnError)
	root := fs.String("root", ".", "repository root")
	versionFlag := fs.String("version", "", "expected version (e.g. 0.2.0)")
	tagFlag := fs.String("tag", "", "expected release tag (e.g. v0.2.0)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	expected := strings.TrimSpace(*versionFlag)
	if tag := strings.TrimSpace(*tagFlag); tag != "" {
		if !strings.HasPrefix(tag, "v") {
			return fmt.Errorf("tag %q must start with v", tag)
		}
		tagVersion := strings.TrimPrefix(tag, "v")
		if expected != "" && expected != tagVersion {
			return fmt.Errorf("--version %q and --tag %q disagree", expected, tag)
		}
		expected = tagVersion
	}
	rootAbs, err := filepath.Abs(*root)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	canonical, issues, err := release.CheckVersion(rootAbs, expected)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		for _, issue := range issues {
			fmt.Fprintln(os.Stderr, "  -", issue.Error())
		}
		return fmt.Errorf("%d version mismatch(es) found", len(issues))
	}
	fmt.Printf("version-check OK: %s (%d archivos)\n", canonical, release.CheckedFileCount)
	return nil
}

func runManifest(args []string) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	root := fs.String("root", ".", "repository root")
	versionFlag := fs.String("version", "", "release version (default: canonical version)")
	tagFlag := fs.String("tag", "", "release tag (default: v<version>)")
	repo := fs.String("repo", release.DefaultRepo, "GitHub repository owner/name")
	exeFlag := fs.String("exe", "", "path to the built executable (required)")
	assetName := fs.String("asset-name", "", "release asset filename (default: basename of --exe)")
	targetFilename := fs.String("target-filename", release.DefaultTargetFilename, "filename stored in the manifest artifact")
	notesFlag := fs.String("notes-file", "", "release notes file (default: release-notes/v<version>.md)")
	outDirFlag := fs.String("out-dir", "dist/release", "directory for stable.json, stable.json.sig and SHA256SUMS.txt")
	keyEnv := fs.String("key-env", "UPDATER_ED25519_KEY", "environment variable containing the base64 Ed25519 seed")
	publishedAtFlag := fs.String("published-at", "", "RFC3339 publication timestamp (default: now UTC)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rootAbs, err := filepath.Abs(*root)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	version := strings.TrimSpace(*versionFlag)
	if version == "" {
		version, err = release.CanonicalVersion(rootAbs)
		if err != nil {
			return err
		}
	}
	version = strings.TrimPrefix(version, "v")
	if err := release.ValidateVersion(version); err != nil {
		return err
	}
	exePath := resolvePath(rootAbs, *exeFlag)
	if exePath == "" {
		return fmt.Errorf("--exe is required")
	}
	notesPath := *notesFlag
	if notesPath == "" {
		notesPath = filepath.Join("release-notes", "v"+version+".md")
	}
	notesPath = resolvePath(rootAbs, notesPath)
	outDir := resolvePath(rootAbs, *outDirFlag)

	seed := os.Getenv(*keyEnv)
	privateKey, err := release.ParsePrivateKeySeed(seed)
	if err != nil {
		return fmt.Errorf("environment %s: %w", *keyEnv, err)
	}
	var publishedAt time.Time
	if strings.TrimSpace(*publishedAtFlag) != "" {
		publishedAt, err = time.Parse(time.RFC3339, strings.TrimSpace(*publishedAtFlag))
		if err != nil {
			return fmt.Errorf("parse --published-at: %w", err)
		}
	}

	assets, err := release.BuildReleaseAssets(release.ManifestOptions{
		Version:        version,
		Tag:            strings.TrimSpace(*tagFlag),
		Repo:           *repo,
		AssetName:      *assetName,
		TargetFilename: *targetFilename,
		ExePath:        exePath,
		NotesPath:      notesPath,
		PublishedAt:    publishedAt,
	}, privateKey, update.PublicKey)
	if err != nil {
		return err
	}
	if err := release.WriteReleaseAssets(outDir, assets); err != nil {
		return err
	}
	fmt.Printf("manifest OK: %s\n", assets.DownloadURL)
	fmt.Printf("  asset: %s (%d bytes)\n", assets.AssetName, assets.Size)
	fmt.Printf("  sha256: %s\n", assets.SHA256Hex)
	fmt.Printf("  files: %s\n", outDir)
	return nil
}

func resolvePath(root, path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, filepath.FromSlash(path))
}
