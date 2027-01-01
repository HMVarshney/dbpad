package profiles

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"dbpad/internal/core"
)

var (
	// ErrNotFound is returned when a profile ID is not configured.
	ErrNotFound = errors.New("unknown profile")
	// ErrSharedProfile is returned when the app is asked to change a profile
	// that comes from the shared team file, which is read-only in the app.
	ErrSharedProfile = errors.New("this profile comes from the shared team file and cannot be changed in the app; edit the shared file instead")
)

// ValidationError is a problem with the submitted profile settings.
type ValidationError struct{ Message string }

func (validationError *ValidationError) Error() string { return validationError.Message }

// Input is what the app submits to create or update a personal profile: a
// profile minus the server-assigned fields (id, origin). ReadOnly is optional;
// when omitted it defaults to Prod, like the file loader does.
type Input struct {
	Name     string    `json:"name"`
	Kind     core.Kind `json:"kind"`
	Host     string    `json:"host"`
	Port     int       `json:"port"`
	Database string    `json:"database"`
	User     string    `json:"user"`
	TLS      bool      `json:"tls"`
	// ReadOnlyUser: see core.Profile.
	ReadOnlyUser string `json:"readOnlyUser"`
	Protocol     string `json:"protocol"`
	ReadOnly     *bool  `json:"readOnly"`
	Prod         bool   `json:"prod"`
	Color        string `json:"color"`
	// Environment is "dev", "local" or "" (guess from the host); Prod always wins in the sidebar.
	Environment string `json:"environment"`
	// Region and AWSProfile are S3-only.
	Region     string `json:"region"`
	AWSProfile string `json:"awsProfile"`
	Engine     string `json:"engine"`
}

// Validate checks the settings that do not depend on other profiles.
func (input Input) Validate() error {
	switch {
	case strings.TrimSpace(input.Name) == "":
		return &ValidationError{"name is required"}
	case input.Kind != core.KindPostgres && input.Kind != core.KindClickHouse && input.Kind != core.KindRedis && input.Kind != core.KindS3:
		return &ValidationError{fmt.Sprintf("kind must be %q, %q, %q or %q", core.KindPostgres, core.KindClickHouse, core.KindRedis, core.KindS3)}
	case input.Kind == core.KindS3 && strings.Trim(strings.TrimSpace(input.Database), "/") == "":
		return &ValidationError{"bucket is required"}
	case input.Kind != core.KindS3 && (input.Region != "" || input.AWSProfile != "" || input.Engine != ""):
		return &ValidationError{"region, AWS profile and engine apply to S3 only"}
	case input.Engine != "" && input.Engine != core.EngineExperimental:
		return &ValidationError{fmt.Sprintf(`engine must be %q or empty`, core.EngineExperimental)}
	case strings.TrimSpace(input.Host) == "" && input.Kind != core.KindS3:
		return &ValidationError{"host is required"}
	case input.Port < 0 || input.Port > 65535:
		return &ValidationError{"port must be between 1 and 65535 (or 0 for the default)"}
	case input.Kind == core.KindRedis && !validRedisDatabase(input.Database):
		return &ValidationError{"redis database must be a number (0, 1, …) or empty"}
	case strings.TrimSpace(input.ReadOnlyUser) != "" && !core.SupportsAI(input.Kind):
		return &ValidationError{"this kind of connection has no read-only user"}
	case input.Protocol != "" && input.Kind != core.KindClickHouse:
		return &ValidationError{"protocol applies to ClickHouse only"}
	case input.Protocol != "" && input.Protocol != "http" && input.Protocol != "native":
		return &ValidationError{`protocol must be "http", "native" or empty`}
	case input.Environment != "" && input.Environment != "dev" && input.Environment != "local":
		return &ValidationError{`environment must be "dev", "local" or empty`}
	}
	return nil
}

// validRedisDatabase accepts "" (database 0) and non-negative integers.
func validRedisDatabase(database string) bool {
	database = strings.TrimSpace(database)
	if database == "" {
		return true
	}
	index, err := strconv.Atoi(database)
	return err == nil && index >= 0
}

// ToProfile builds a profile from validated input with the given ID and origin.
func (input Input) ToProfile(profileID string, origin string) core.Profile {
	readOnly := input.Prod
	if input.ReadOnly != nil {
		readOnly = *input.ReadOnly
	}
	return core.Profile{
		ID:           profileID,
		Name:         strings.TrimSpace(input.Name),
		Kind:         input.Kind,
		Host:         strings.TrimSpace(input.Host),
		Port:         input.Port,
		Database:     strings.TrimSpace(input.Database),
		User:         strings.TrimSpace(input.User),
		TLS:          input.TLS,
		ReadOnlyUser: strings.TrimSpace(input.ReadOnlyUser),
		Protocol:     input.Protocol,
		ReadOnly:     readOnly,
		Prod:         input.Prod,
		Color:        input.Color,
		Environment:  input.Environment,
		Region:       strings.TrimSpace(input.Region),
		AWSProfile:   strings.TrimSpace(input.AWSProfile),
		Engine:       input.Engine,
		Origin:       origin,
	}
}

// personalFileHeader is written at the top of the personal file on every save.
const personalFileHeader = "# Managed by dbpad; passwords are stored in the system's keychain.\n"

// Registry holds the loaded profiles. The shared file is read-only; changes
// go to the personal file, which is rewritten atomically.
type Registry struct {
	sharedPath   string
	personalPath string

	registryMutex    sync.Mutex
	sharedProfiles   []core.Profile
	personalProfiles []core.Profile
}

// NewRegistry loads both files (either path may be empty or missing).
func NewRegistry(sharedPath string, personalPath string) (*Registry, error) {
	registry := &Registry{sharedPath: sharedPath, personalPath: personalPath}
	if err := registry.reloadLocked(); err != nil {
		return nil, err
	}
	return registry, nil
}

// reloadLocked rereads both files. The caller holds registryMutex (or the
// registry is not shared yet).
func (registry *Registry) reloadLocked() error {
	loadedProfiles, err := Load(registry.sharedPath, registry.personalPath)
	if err != nil {
		return err
	}
	registry.sharedProfiles, registry.personalProfiles = nil, nil
	for _, profile := range loadedProfiles {
		if profile.Origin == "shared" {
			registry.sharedProfiles = append(registry.sharedProfiles, profile)
		} else {
			registry.personalProfiles = append(registry.personalProfiles, profile)
		}
	}
	return nil
}

// Reload rereads both files, for a process that does not make the changes itself (dbpad-mcp). On an error the loaded
// profiles stay as they were.
func (registry *Registry) Reload() error {
	registry.registryMutex.Lock()
	defer registry.registryMutex.Unlock()
	return registry.reloadLocked()
}

// List returns all profiles sorted by name.
func (registry *Registry) List() []core.Profile {
	registry.registryMutex.Lock()
	defer registry.registryMutex.Unlock()
	allProfiles := make([]core.Profile, 0, len(registry.sharedProfiles)+len(registry.personalProfiles))
	allProfiles = append(allProfiles, registry.sharedProfiles...)
	allProfiles = append(allProfiles, registry.personalProfiles...)
	sort.SliceStable(allProfiles, func(left, right int) bool { return allProfiles[left].Name < allProfiles[right].Name })
	return allProfiles
}

// ByID returns one profile.
func (registry *Registry) ByID(profileID string) (core.Profile, bool) {
	registry.registryMutex.Lock()
	defer registry.registryMutex.Unlock()
	for _, profile := range registry.sharedProfiles {
		if profile.ID == profileID {
			return profile, true
		}
	}
	for _, profile := range registry.personalProfiles {
		if profile.ID == profileID {
			return profile, true
		}
	}
	return core.Profile{}, false
}

// Create validates the input, assigns an ID and saves a new personal profile.
func (registry *Registry) Create(input Input) (core.Profile, error) {
	if err := input.Validate(); err != nil {
		return core.Profile{}, err
	}
	registry.registryMutex.Lock()
	defer registry.registryMutex.Unlock()
	if err := registry.checkNameUniqueLocked(input.Name, ""); err != nil {
		return core.Profile{}, err
	}
	newProfile := input.ToProfile(registry.newIDLocked(input.Name), "personal")
	updatedProfiles := append(append([]core.Profile{}, registry.personalProfiles...), newProfile)
	if err := writePersonalFile(registry.personalPath, updatedProfiles); err != nil {
		return core.Profile{}, err
	}
	registry.personalProfiles = updatedProfiles
	return newProfile, nil
}

// Update replaces the settings of a personal profile; its ID never changes.
func (registry *Registry) Update(profileID string, input Input) (core.Profile, error) {
	registry.registryMutex.Lock()
	defer registry.registryMutex.Unlock()
	position, err := registry.personalPositionLocked(profileID)
	if err != nil {
		return core.Profile{}, err
	}
	if err := input.Validate(); err != nil {
		return core.Profile{}, err
	}
	if err := registry.checkNameUniqueLocked(input.Name, profileID); err != nil {
		return core.Profile{}, err
	}
	updatedProfile := input.ToProfile(profileID, "personal")
	updatedProfiles := append([]core.Profile{}, registry.personalProfiles...)
	updatedProfiles[position] = updatedProfile
	if err := writePersonalFile(registry.personalPath, updatedProfiles); err != nil {
		return core.Profile{}, err
	}
	registry.personalProfiles = updatedProfiles
	return updatedProfile, nil
}

// Delete removes a personal profile.
func (registry *Registry) Delete(profileID string) error {
	registry.registryMutex.Lock()
	defer registry.registryMutex.Unlock()
	position, err := registry.personalPositionLocked(profileID)
	if err != nil {
		return err
	}
	remainingProfiles := append([]core.Profile{}, registry.personalProfiles[:position]...)
	remainingProfiles = append(remainingProfiles, registry.personalProfiles[position+1:]...)
	if err := writePersonalFile(registry.personalPath, remainingProfiles); err != nil {
		return err
	}
	registry.personalProfiles = remainingProfiles
	return nil
}

// personalPositionLocked finds a personal profile, or explains why the ID
// cannot be changed (shared or unknown).
func (registry *Registry) personalPositionLocked(profileID string) (int, error) {
	for position, profile := range registry.personalProfiles {
		if profile.ID == profileID {
			return position, nil
		}
	}
	for _, profile := range registry.sharedProfiles {
		if profile.ID == profileID {
			return 0, ErrSharedProfile
		}
	}
	return 0, fmt.Errorf("%w: %s", ErrNotFound, profileID)
}

// checkNameUniqueLocked rejects a name used (case-insensitively) by any
// profile other than exceptID.
func (registry *Registry) checkNameUniqueLocked(name string, exceptID string) error {
	wantedName := strings.ToLower(strings.TrimSpace(name))
	for _, profileGroup := range [][]core.Profile{registry.sharedProfiles, registry.personalProfiles} {
		for _, profile := range profileGroup {
			if profile.ID != exceptID && strings.ToLower(strings.TrimSpace(profile.Name)) == wantedName {
				return &ValidationError{fmt.Sprintf("a profile named %q already exists", profile.Name)}
			}
		}
	}
	return nil
}

// newIDLocked returns a slug of the name plus a short random suffix that no
// profile uses yet, e.g. "prod-clickhouse-3fa2".
func (registry *Registry) newIDLocked(name string) string {
	slug := slugify(name)
	for {
		suffixBytes := make([]byte, 2)
		if _, err := rand.Read(suffixBytes); err != nil {
			panic("profiles: no randomness available: " + err.Error())
		}
		candidateID := slug + "-" + hex.EncodeToString(suffixBytes)
		if _, taken := registry.byIDLocked(candidateID); !taken {
			return candidateID
		}
	}
}

func (registry *Registry) byIDLocked(profileID string) (core.Profile, bool) {
	for _, profileGroup := range [][]core.Profile{registry.sharedProfiles, registry.personalProfiles} {
		for _, profile := range profileGroup {
			if profile.ID == profileID {
				return profile, true
			}
		}
	}
	return core.Profile{}, false
}

// slugify lowercases a name and collapses runs of other characters into "-".
func slugify(name string) string {
	var slug strings.Builder
	pendingSeparator := false
	for _, character := range strings.ToLower(name) {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			if pendingSeparator && slug.Len() > 0 {
				slug.WriteByte('-')
			}
			pendingSeparator = false
			slug.WriteRune(character)
		} else {
			pendingSeparator = true
		}
		if slug.Len() >= 40 {
			break
		}
	}
	if slug.Len() == 0 {
		return "profile"
	}
	return slug.String()
}

// writePersonalFile atomically replaces the personal file: write a temp file
// in the same directory (mode 0600), fsync, rename.
func writePersonalFile(path string, personalProfiles []core.Profile) error {
	if path == "" {
		return errors.New("no personal profiles file configured")
	}
	entries := make([]profileEntry, 0, len(personalProfiles))
	for _, profile := range personalProfiles {
		readOnly := profile.ReadOnly
		entries = append(entries, profileEntry{Profile: profile, ReadOnly: &readOnly})
	}
	encoded, err := yaml.Marshal(fileFormat{Profiles: entries})
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	temporaryFile, err := os.CreateTemp(directory, ".profiles-*.tmp") // created with mode 0600
	if err != nil {
		return err
	}
	temporaryPath := temporaryFile.Name()
	succeeded := false
	defer func() {
		if !succeeded {
			_ = temporaryFile.Close()
			_ = os.Remove(temporaryPath)
		}
	}()
	if _, err := temporaryFile.WriteString(personalFileHeader); err != nil {
		return err
	}
	if _, err := temporaryFile.Write(encoded); err != nil {
		return err
	}
	if err := temporaryFile.Sync(); err != nil {
		return err
	}
	if err := temporaryFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return err
	}
	succeeded = true
	if directoryHandle, err := os.Open(directory); err == nil {
		_ = directoryHandle.Sync()
		_ = directoryHandle.Close()
	}
	return nil
}
