package containers

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// Inventory treats paths containing the product name as control components.
const communityRoot = "/srv/compose-apps"

var communityName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
var communityFile = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,95}$`)

func communityRequest(payload json.RawMessage, policy Policy) (json.RawMessage, error) {
	var in struct {
		Project string            `json:"project"`
		Compose string            `json:"compose"`
		Files   map[string]string `json:"files"`
	}
	if json.Unmarshal(payload, &in) != nil || !communityName.MatchString(in.Project) || len(in.Compose) == 0 || len(in.Compose) > 64<<10 {
		return nil, errors.New("invalid community project")
	}
	dir := filepath.Join(communityRoot, in.Project)
	path := filepath.Join(dir, "compose.yaml")
	return encode(composeRequest{
		Action: "community-create", Policy: policy, Templates: in.Files,
		Target: Target{Kind: "compose", Name: in.Project, Directory: dir, Files: []string{path}},
		Files:  []File{{Path: path, Content: in.Compose}},
	})
}

func stageCommunity(root string, t Target, files map[string]string) (func(), error) {
	if !communityName.MatchString(t.Name) || t.Directory != filepath.Join(root, t.Name) || len(files) > 8 {
		return nil, errors.New("invalid community directory or file count")
	}
	total := 0
	for name, content := range files {
		total += len(content)
		if !communityFile.MatchString(name) || name == "compose.yaml" || content == "" || total > 128<<10 {
			return nil, errors.New("invalid community file")
		}
	}
	if err := os.Mkdir(t.Directory, 0750); err != nil {
		return nil, errors.New("community project directory already exists or cannot be created")
	}
	var created []string
	cleanup := func() {
		for _, path := range created {
			_ = os.Remove(path)
		}
		_ = os.Remove(t.Directory)
	}
	for name, content := range files {
		path := filepath.Join(t.Directory, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil {
			cleanup()
			return nil, err
		}
		created = append(created, path)
		if _, err = f.WriteString(content); err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err != nil || closeErr != nil {
			cleanup()
			return nil, errors.New("cannot persist community configuration")
		}
	}
	return cleanup, nil
}
