package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type openCodeFolders struct {
	Version int    `json:"version"`
	XDG     string `json:"xdg_config_home,omitempty"`
	Config  string `json:"opencode_config,omitempty"`
}

func foldersPath(home string) string {
	return filepath.Join(home, ".config", "kei", "opencode-folders.json")
}
func readFolders(home string) openCodeFolders {
	var f openCodeFolders
	b, err := os.ReadFile(foldersPath(home))
	if err != nil || json.Unmarshal(b, &f) != nil || f.Version != 1 {
		return openCodeFolders{}
	}
	if !filepath.IsAbs(f.XDG) || !dirExists(f.XDG) {
		f.XDG = ""
	}
	if !filepath.IsAbs(f.Config) || !dirExists(filepath.Dir(f.Config)) {
		f.Config = ""
	}
	return f
}

// RememberOpenCodeFolders updates the remembered paths only for an interactive invocation.
func RememberOpenCodeFolders(env Env, interactive bool) error {
	if !interactive || env.Home == "" {
		return nil
	}
	xdg, config := env.getenv("XDG_CONFIG_HOME"), env.getenv("OPENCODE_CONFIG")
	for _, p := range []string{xdg, config} {
		if p != "" {
			if !filepath.IsAbs(p) {
				return nil
			}
			if _, err := os.Stat(p); err != nil {
				return nil
			}
		}
	}
	path := foldersPath(env.Home)
	if xdg == "" && config == "" {
		f := readFolders(env.Home)
		if f.Config != "" {
			if fileExists(f.Config) {
				return nil
			}
		} else if f.XDG != "" {
			for _, n := range opencodeConfigName() {
				if fileExists(filepath.Join(f.XDG, "opencode", n)) {
					return nil
				}
			}
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(openCodeFolders{Version: 1, XDG: xdg, Config: config})
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".opencode-folders-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// RememberedOpenCodeFolder returns the remembered sync directory, if usable.
func RememberedOpenCodeFolder(home string) string {
	f := readFolders(home)
	if f.Config != "" {
		return filepath.Dir(f.Config)
	}
	if f.XDG != "" {
		return filepath.Join(f.XDG, "opencode")
	}
	return ""
}
