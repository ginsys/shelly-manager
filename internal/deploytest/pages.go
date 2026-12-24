package deploytest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// pageBlock is a YAML block of a guide with the line that says where it goes:
//
//	<!-- direct: <id> <file> -->      the block is the whole file
//	<!-- direct: <id> add <file> -->  its list entries are added under the keys of the same name
//	<!-- direct: <id> set <file> -->  its keys replace the keys of the same name
var pageBlock = regexp.MustCompile("(?ms)^ *<!-- direct: ([a-z-]+)(?: (add|set))? ([^ ]+) -->\n+( *)```yaml\n(.*?)^ *```$")

// PageFolder writes into dir the files that a guide shows under the ids, in the order of the ids, as an
// administrator copies them.
func PageFolder(page []byte, dir string, ids ...string) error {
	blocks := pageBlock.FindAllStringSubmatch(string(page), -1)
	for _, id := range ids {
		found := false
		for _, block := range blocks {
			if block[1] != id {
				continue
			}
			found = true
			indent := regexp.MustCompile(`(?m)^` + block[4])
			if err := pageFile(filepath.Join(dir, block[3]), block[2], indent.ReplaceAllString(block[5], "")); err != nil {
				return fmt.Errorf("block %q, %s: %w", id, block[3], err)
			}
		}
		if !found {
			return fmt.Errorf("the guide has no block %q", id)
		}
	}
	return nil
}

func pageFile(path, how, body string) error {
	if how == "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(body), 0o600)
	}
	old, err := os.ReadFile(path) // #nosec G304 -- a file this function wrote
	if err != nil {
		return err
	}
	file, change := map[string]any{}, map[string]any{}
	if err = yaml.Unmarshal(old, &file); err != nil {
		return err
	}
	if err = yaml.NewDecoder(strings.NewReader(body)).Decode(&change); err != nil {
		return err
	}
	for key, value := range change {
		if how == "set" {
			file[key] = value
			continue
		}
		list, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s: only a list can be added to", key)
		}
		old, _ := file[key].([]any)
		file[key] = append(old, list...)
	}
	data, err := yaml.Marshal(file)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}
