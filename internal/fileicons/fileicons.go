// Package fileicons owns the per-family file-type icons used by the Windows
// shell associations: Word, Excel, PowerPoint and a generic document icon for
// every other extension.
//
// The .ico assets are generated from build/filetype-icons/*.svg by
// `build/icon-work/make-ico.js` (see build/icon-work/README.md). They are kept
// in the repo so the binary does not depend on the SVG renderer at build time.
package fileicons

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed assets/docx.ico
var docxIcon []byte

//go:embed assets/xlsx.ico
var xlsxIcon []byte

//go:embed assets/pptx.ico
var pptxIcon []byte

//go:embed assets/generic.ico
var genericIcon []byte

// Icon is one file-type icon together with the ProgID and extensions it owns.
type Icon struct {
	// Name is the asset base name ("docx", "xlsx", "pptx", "generic").
	Name string
	// ProgID is the HKCU\Software\Classes key Windows associates the type with.
	ProgID string
	// Description is the human readable type name stored in the ProgID key.
	Description string
	// Extensions are the normalized extensions that map to this icon.
	Extensions []string
	// Data is the multi-resolution .ico payload.
	Data []byte
}

// Generic is the fallback for every extension that is not an Office format.
var Generic = Icon{
	Name:        "generic",
	ProgID:      "Go2Drive.Document",
	Description: "Documento abrible con Go2Drive",
	Data:        genericIcon,
}

// families lists the Office-specific icons. ".csv" ships with Excel because
// that is the application Windows users expect to open it.
var families = []Icon{
	{
		Name:        "docx",
		ProgID:      "Go2Drive.Document.Word",
		Description: "Documento de Word",
		Extensions:  []string{".docx", ".doc"},
		Data:        docxIcon,
	},
	{
		Name:        "xlsx",
		ProgID:      "Go2Drive.Document.Excel",
		Description: "Planilla de Excel",
		Extensions:  []string{".xlsx", ".xls", ".csv"},
		Data:        xlsxIcon,
	},
	{
		Name:        "pptx",
		ProgID:      "Go2Drive.Document.PowerPoint",
		Description: "Presentación de PowerPoint",
		Extensions:  []string{".pptx", ".ppt"},
		Data:        pptxIcon,
	},
}

// Families returns the Office-specific icons in a stable order.
func Families() []Icon {
	return append([]Icon(nil), families...)
}

// All returns the Office families followed by the generic icon.
func All() []Icon {
	all := make([]Icon, 0, len(families)+1)
	all = append(all, families...)
	return append(all, Generic)
}

// ForExtension returns the icon that represents ext. It accepts ".DOCX" or
// "docx" and falls back to Generic for anything unknown.
func ForExtension(ext string) Icon {
	normalized := normalizeExt(ext)
	for _, icon := range families {
		for _, candidate := range icon.Extensions {
			if candidate == normalized {
				return icon
			}
		}
	}
	return Generic
}

// FileName is the .ico file name written to disk.
func (i Icon) FileName() string {
	return i.Name + ".ico"
}

// WriteAll materializes every icon inside dir and returns the path by Name.
// Files whose content already matches are left untouched, which avoids
// replacing a file Explorer may have open.
func WriteAll(dir string) (map[string]string, error) {
	if dir == "" {
		return nil, fmt.Errorf("empty icon directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create icon directory %q: %w", dir, err)
	}

	icons := All()
	paths := make(map[string]string, len(icons))
	for _, icon := range icons {
		target := filepath.Join(dir, icon.FileName())
		if err := writeIfChanged(target, icon.Data); err != nil {
			return nil, err
		}
		paths[icon.Name] = target
	}
	return paths, nil
}

func writeIfChanged(path string, data []byte) error {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, data) {
		return nil
	}

	temp, err := os.CreateTemp(filepath.Dir(path), ".icon-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp icon for %q: %w", path, err)
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()

	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write temp icon for %q: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temp icon for %q: %w", path, err)
	}
	if err := os.Rename(tempName, path); err != nil {
		return fmt.Errorf("replace icon %q: %w", path, err)
	}
	return nil
}

func normalizeExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}
