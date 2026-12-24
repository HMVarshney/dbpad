// Package profiles loads connection profiles: a shared team file (kept in a
// team repo, no secrets) plus a personal file for local additions.
package profiles

import (
	"errors"
	"fmt"
	"os"
	"sort"

	"gopkg.in/yaml.v3"

	"dbpad/internal/core"
)

// fileFormat is the YAML layout of a profiles file.
type fileFormat struct {
	Profiles []profileEntry `yaml:"profiles"`
}

// profileEntry mirrors core.Profile but keeps read_only optional, so a prod
// profile without an explicit read_only defaults to read-only.
type profileEntry struct {
	core.Profile `yaml:",inline"`
	ReadOnly     *bool `yaml:"read_only"`
}

// supportedKinds are the kinds v1 can open.
var supportedKinds = map[core.Kind]bool{core.KindPostgres: true, core.KindClickHouse: true, core.KindRedis: true, core.KindS3: true}

// Load reads the shared and personal files (either path may be empty or
// missing) and returns profiles sorted by name. IDs must be unique across
// both files.
func Load(sharedPath string, personalPath string) ([]core.Profile, error) {
	var loadedProfiles []core.Profile
	seenOrigins := map[string]string{}
	for _, source := range []struct{ path, origin string }{{sharedPath, "shared"}, {personalPath, "personal"}} {
		fileProfiles, err := loadFile(source.path, source.origin)
		if err != nil {
			return nil, err
		}
		for _, profile := range fileProfiles {
			if previousOrigin, duplicate := seenOrigins[profile.ID]; duplicate {
				return nil, fmt.Errorf("profile id %q is defined in both the %s and %s files", profile.ID, previousOrigin, profile.Origin)
			}
			seenOrigins[profile.ID] = profile.Origin
			loadedProfiles = append(loadedProfiles, profile)
		}
	}
	sort.SliceStable(loadedProfiles, func(left, right int) bool { return loadedProfiles[left].Name < loadedProfiles[right].Name })
	return loadedProfiles, nil
}

func loadFile(path string, origin string) ([]core.Profile, error) {
	if path == "" {
		return nil, nil
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var parsed fileFormat
	if err := yaml.Unmarshal(content, &parsed); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	fileProfiles := make([]core.Profile, 0, len(parsed.Profiles))
	for index, entry := range parsed.Profiles {
		profile := entry.Profile
		profile.Origin = origin
		switch {
		case profile.ID == "":
			return nil, fmt.Errorf("%s: profile %d has no id", path, index+1)
		case !supportedKinds[profile.Kind]:
			return nil, fmt.Errorf("%s: profile %q has unsupported kind %q", path, profile.ID, profile.Kind)
		case profile.Host == "" && profile.Kind != core.KindS3:
			return nil, fmt.Errorf("%s: profile %q has no host", path, profile.ID)
		case profile.Database == "" && profile.Kind == core.KindS3:
			return nil, fmt.Errorf("%s: profile %q has no bucket (database)", path, profile.ID)
		}
		if profile.Name == "" {
			profile.Name = profile.ID
		}
		if entry.ReadOnly != nil {
			profile.ReadOnly = *entry.ReadOnly
		} else {
			profile.ReadOnly = profile.Prod
		}
		fileProfiles = append(fileProfiles, profile)
	}
	return fileProfiles, nil
}
