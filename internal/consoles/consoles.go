// Package consoles saves query consoles as plain .sql files, one folder per
// connection: <root>/<connection id>/<console name>.sql plus a small sidecar
// (.consoles.json) with per-console metadata. The server owns the files; the
// client only knows opaque console ids and never sends a path.
package consoles

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	sidecarFileName = ".consoles.json"
	trashFolderName = ".trash"
	fileExtension   = ".sql"
	baseConsoleName = "console"
	// MaxNameLength is the longest allowed console (and connection id) name, in characters.
	MaxNameLength = 100
	// TrashRetention is how long trashed consoles are kept before startup pruning removes them.
	TrashRetention = 30 * 24 * time.Hour
)

var (
	// ErrNotFound is returned for an unknown console id or connection.
	ErrNotFound = errors.New("console not found")
	// ErrNameTaken is returned when a rename collides with another console of the connection.
	ErrNameTaken = errors.New("a console with this name already exists")
)

// NameError describes a rejected console name (or connection id).
type NameError struct{ Message string }

func (nameError *NameError) Error() string { return nameError.Message }

// ConflictError is returned by Save when the file changed on disk since the
// caller's base version (edited outside dbpad). It carries what is on disk.
type ConflictError struct {
	Text       string
	ModifiedAt time.Time
}

func (conflictError *ConflictError) Error() string {
	return "the console file was changed outside dbpad"
}

// Console is a console's metadata.
type Console struct {
	ID           string    `json:"id"`
	ProfileID    string    `json:"-"`
	Name         string    `json:"name"`
	Database     string    `json:"database"`
	SizeBytes    int64     `json:"sizeBytes"`
	ModifiedAt   time.Time `json:"modifiedAt"`
	LastOpenedAt time.Time `json:"lastOpenedAt"`
}

// sidecarEntry is one console in .consoles.json.
type sidecarEntry struct {
	ID           string    `json:"id"`
	File         string    `json:"file"`
	Database     string    `json:"database"`
	CreatedAt    time.Time `json:"createdAt"`
	LastOpenedAt time.Time `json:"lastOpenedAt"`
}

type sidecarFile struct {
	Consoles []sidecarEntry `json:"consoles"`
}

// folder is the in-memory state of one connection's console folder.
type folder struct {
	profileID string
	entries   []*sidecarEntry
}

// Store manages the console files under a root directory.
type Store struct {
	root string
	now  func() time.Time

	mutex   sync.Mutex
	folders map[string]*folder // by connection id
}

// NewStore opens (creating it) <dataDirectory>/consoles and indexes the existing consoles.
func NewStore(dataDirectory string) (*Store, error) {
	root := filepath.Join(dataDirectory, "consoles")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	store := &Store{root: root, now: time.Now, folders: map[string]*folder{}}
	directoryEntries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, directoryEntry := range directoryEntries {
		if !directoryEntry.IsDir() || strings.HasPrefix(directoryEntry.Name(), ".") {
			continue
		}
		if _, err := store.loadFolder(directoryEntry.Name()); err != nil {
			return nil, err
		}
	}
	return store, nil
}

// ---------- names ----------

var windowsReservedNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)

// windowsNameProblem says why Windows cannot name a file like this ("" = it can). A ":" would even hide the text in a
// side stream of another file.
func windowsNameProblem(name string) string {
	switch {
	case strings.ContainsAny(name, `<>:"|?*`):
		return `name must not contain < > : " | ? or *`
	case strings.HasSuffix(name, "."):
		return "name must not end with a dot"
	case windowsReservedNames.MatchString(name):
		return "Windows reserves this name"
	}
	return ""
}

// ValidateName checks a console name (without the .sql extension).
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return &NameError{"name must not be empty"}
	}
	if name != strings.TrimSpace(name) {
		return &NameError{"name must not start or end with a space"}
	}
	if utf8.RuneCountInString(name) > MaxNameLength {
		return &NameError{fmt.Sprintf("name must be at most %d characters", MaxNameLength)}
	}
	if strings.HasPrefix(name, ".") {
		return &NameError{"name must not start with a dot"}
	}
	if strings.ContainsAny(name, `/\`) {
		return &NameError{"name must not contain / or \\"}
	}
	if problem := windowsNameProblem(name); runtime.GOOS == "windows" && problem != "" {
		return &NameError{problem}
	}
	if strings.Contains(name, "..") {
		return &NameError{"name must not contain .."}
	}
	for _, character := range name {
		if unicode.IsControl(character) {
			return &NameError{"name must not contain control characters"}
		}
	}
	if !utf8.ValidString(name) {
		return &NameError{"name must be valid UTF-8"}
	}
	return nil
}

// normalizeName strips a typed ".sql" suffix.
func normalizeName(name string) string {
	return strings.TrimSuffix(strings.TrimSpace(name), fileExtension)
}

func lowerName(name string) string { return strings.ToLower(name) }

// folderPath returns the validated folder of a connection, always inside the root.
func (store *Store) folderPath(profileID string) (string, error) {
	if err := ValidateName(profileID); err != nil {
		return "", &NameError{"invalid connection id: " + err.Error()}
	}
	return store.contained(store.root, profileID)
}

// contained joins parent and child and verifies the result stays strictly inside parent.
func (store *Store) contained(parent string, child string) (string, error) {
	joined := filepath.Join(parent, child)
	relative, err := filepath.Rel(parent, joined)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", &NameError{"path escapes the console folder"}
	}
	return joined, nil
}

func (store *Store) filePath(profileID string, fileName string) (string, error) {
	folderDirectory, err := store.folderPath(profileID)
	if err != nil {
		return "", err
	}
	return store.contained(folderDirectory, fileName)
}

// ---------- sidecar ----------

// loadFolder reads a connection's sidecar (missing = empty) and returns its state.
func (store *Store) loadFolder(profileID string) (*folder, error) {
	if existing, found := store.folders[profileID]; found {
		return existing, nil
	}
	folderDirectory, err := store.folderPath(profileID)
	if err != nil {
		return nil, err
	}
	loaded := &folder{profileID: profileID}
	sidecarBytes, err := os.ReadFile(filepath.Join(folderDirectory, sidecarFileName))
	switch {
	case err == nil:
		var decoded sidecarFile
		if err := json.Unmarshal(sidecarBytes, &decoded); err != nil {
			return nil, fmt.Errorf("reading %s of %s: %w", sidecarFileName, profileID, err)
		}
		for index := range decoded.Consoles {
			loaded.entries = append(loaded.entries, &decoded.Consoles[index])
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	store.folders[profileID] = loaded
	return loaded, nil
}

func (store *Store) saveSidecar(loadedFolder *folder) error {
	folderDirectory, err := store.folderPath(loadedFolder.profileID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folderDirectory, 0o700); err != nil {
		return err
	}
	decoded := sidecarFile{Consoles: make([]sidecarEntry, 0, len(loadedFolder.entries))}
	for _, entry := range loadedFolder.entries {
		decoded.Consoles = append(decoded.Consoles, *entry)
	}
	sidecarBytes, err := json.MarshalIndent(decoded, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(folderDirectory, sidecarFileName), sidecarBytes)
}

// writeFileAtomic writes a temp file (0600) next to the target, fsyncs it and renames it over the target.
func writeFileAtomic(targetPath string, content []byte) error {
	temporaryFile, err := os.CreateTemp(filepath.Dir(targetPath), ".tmp-*")
	if err != nil {
		return err
	}
	temporaryPath := temporaryFile.Name()
	cleanup := func() { _ = os.Remove(temporaryPath) }
	if _, err := temporaryFile.Write(content); err != nil {
		_ = temporaryFile.Close()
		cleanup()
		return err
	}
	if err := temporaryFile.Chmod(0o600); err != nil {
		_ = temporaryFile.Close()
		cleanup()
		return err
	}
	if err := temporaryFile.Sync(); err != nil {
		_ = temporaryFile.Close()
		cleanup()
		return err
	}
	if err := temporaryFile.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(temporaryPath, targetPath); err != nil {
		cleanup()
		return err
	}
	return nil
}

// ---------- lookups ----------

func entryName(entry *sidecarEntry) string { return strings.TrimSuffix(entry.File, fileExtension) }

func (loadedFolder *folder) nameInUse(name string, exceptID string) bool {
	for _, entry := range loadedFolder.entries {
		if entry.ID != exceptID && lowerName(entryName(entry)) == lowerName(name) {
			return true
		}
	}
	return false
}

// findByID locates a console by its opaque id across all connection folders.
func (store *Store) findByID(consoleID string) (*folder, *sidecarEntry) {
	for _, loadedFolder := range store.folders {
		for _, entry := range loadedFolder.entries {
			if entry.ID == consoleID {
				return loadedFolder, entry
			}
		}
	}
	return nil, nil
}

func newConsoleID() (string, error) {
	randomBytes := make([]byte, 16)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(randomBytes), nil
}

func (store *Store) describe(loadedFolder *folder, entry *sidecarEntry) (Console, error) {
	filePath, err := store.filePath(loadedFolder.profileID, entry.File)
	if err != nil {
		return Console{}, err
	}
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Console{}, ErrNotFound
		}
		return Console{}, err
	}
	return Console{
		ID: entry.ID, ProfileID: loadedFolder.profileID, Name: entryName(entry), Database: entry.Database,
		SizeBytes: fileInfo.Size(), ModifiedAt: fileInfo.ModTime(), LastOpenedAt: entry.LastOpenedAt,
	}, nil
}

// reconcile drops entries whose file is gone and adopts .sql files created outside dbpad.
func (store *Store) reconcile(loadedFolder *folder) error {
	folderDirectory, err := store.folderPath(loadedFolder.profileID)
	if err != nil {
		return err
	}
	directoryEntries, err := os.ReadDir(folderDirectory)
	if errors.Is(err, os.ErrNotExist) {
		if len(loadedFolder.entries) == 0 {
			return nil
		}
		loadedFolder.entries = nil
		return nil
	}
	if err != nil {
		return err
	}
	filesOnDisk := map[string]os.DirEntry{}
	for _, directoryEntry := range directoryEntries {
		if directoryEntry.Type().IsRegular() && strings.HasSuffix(directoryEntry.Name(), fileExtension) {
			filesOnDisk[directoryEntry.Name()] = directoryEntry
		}
	}
	changed := false
	kept := loadedFolder.entries[:0]
	known := map[string]bool{}
	for _, entry := range loadedFolder.entries {
		if _, present := filesOnDisk[entry.File]; present {
			kept = append(kept, entry)
			known[entry.File] = true
		} else {
			changed = true
		}
	}
	loadedFolder.entries = kept
	adoptedNames := make([]string, 0)
	for fileName := range filesOnDisk {
		if !known[fileName] && ValidateName(strings.TrimSuffix(fileName, fileExtension)) == nil {
			adoptedNames = append(adoptedNames, fileName)
		}
	}
	sort.Strings(adoptedNames)
	for _, fileName := range adoptedNames {
		consoleID, err := newConsoleID()
		if err != nil {
			return err
		}
		fileInfo, err := filesOnDisk[fileName].Info()
		if err != nil {
			continue
		}
		loadedFolder.entries = append(loadedFolder.entries, &sidecarEntry{
			ID: consoleID, File: fileName, CreatedAt: fileInfo.ModTime(), LastOpenedAt: fileInfo.ModTime(),
		})
		changed = true
	}
	if changed {
		return store.saveSidecar(loadedFolder)
	}
	return nil
}

// ---------- operations ----------

// List returns the connection's consoles, most recently modified first.
func (store *Store) List(profileID string) ([]Console, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	loadedFolder, err := store.loadFolder(profileID)
	if err != nil {
		return nil, err
	}
	if err := store.reconcile(loadedFolder); err != nil {
		return nil, err
	}
	listed := make([]Console, 0, len(loadedFolder.entries))
	for _, entry := range loadedFolder.entries {
		described, err := store.describe(loadedFolder, entry)
		if err != nil {
			continue
		}
		listed = append(listed, described)
	}
	sort.SliceStable(listed, func(first int, second int) bool {
		if !listed[first].ModifiedAt.Equal(listed[second].ModifiedAt) {
			return listed[first].ModifiedAt.After(listed[second].ModifiedAt)
		}
		return listed[first].LastOpenedAt.After(listed[second].LastOpenedAt)
	})
	return listed, nil
}

// Create makes the next numbered console (console, console_1, console_2, ...) with an empty file.
func (store *Store) Create(profileID string, database string) (Console, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	loadedFolder, err := store.loadFolder(profileID)
	if err != nil {
		return Console{}, err
	}
	if err := store.reconcile(loadedFolder); err != nil {
		return Console{}, err
	}
	folderDirectory, err := store.folderPath(profileID)
	if err != nil {
		return Console{}, err
	}
	if err := os.MkdirAll(folderDirectory, 0o700); err != nil {
		return Console{}, err
	}
	consoleID, err := newConsoleID()
	if err != nil {
		return Console{}, err
	}
	for suffix := 0; ; suffix++ {
		name := baseConsoleName
		if suffix > 0 {
			name = fmt.Sprintf("%s_%d", baseConsoleName, suffix)
		}
		if loadedFolder.nameInUse(name, "") {
			continue
		}
		filePath, err := store.filePath(profileID, name+fileExtension)
		if err != nil {
			return Console{}, err
		}
		// O_EXCL also skips names whose file exists on disk but differs in case on a case-insensitive filesystem.
		createdFile, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return Console{}, err
		}
		if err := createdFile.Close(); err != nil {
			return Console{}, err
		}
		now := store.now()
		entry := &sidecarEntry{ID: consoleID, File: name + fileExtension, Database: database, CreatedAt: now, LastOpenedAt: now}
		loadedFolder.entries = append(loadedFolder.entries, entry)
		if err := store.saveSidecar(loadedFolder); err != nil {
			loadedFolder.entries = loadedFolder.entries[:len(loadedFolder.entries)-1]
			_ = os.Remove(filePath)
			return Console{}, err
		}
		return store.describe(loadedFolder, entry)
	}
}

// Open returns the console with its text and marks it as just opened.
func (store *Store) Open(consoleID string) (Console, string, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	loadedFolder, entry := store.findByID(consoleID)
	if entry == nil {
		return Console{}, "", ErrNotFound
	}
	filePath, err := store.filePath(loadedFolder.profileID, entry.File)
	if err != nil {
		return Console{}, "", err
	}
	textBytes, err := os.ReadFile(filePath)
	if errors.Is(err, os.ErrNotExist) {
		return Console{}, "", ErrNotFound
	}
	if err != nil {
		return Console{}, "", err
	}
	entry.LastOpenedAt = store.now()
	if err := store.saveSidecar(loadedFolder); err != nil {
		return Console{}, "", err
	}
	described, err := store.describe(loadedFolder, entry)
	return described, string(textBytes), err
}

// Save writes the text. When baseModifiedAt is non-nil and the file's modification time differs
// (it was changed outside dbpad), nothing is written and a *ConflictError carries the disk text.
// A file deleted outside dbpad is recreated so the user's text is never lost.
func (store *Store) Save(consoleID string, text string, baseModifiedAt *time.Time) (Console, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	loadedFolder, entry := store.findByID(consoleID)
	if entry == nil {
		return Console{}, ErrNotFound
	}
	filePath, err := store.filePath(loadedFolder.profileID, entry.File)
	if err != nil {
		return Console{}, err
	}
	if baseModifiedAt != nil {
		if fileInfo, err := os.Stat(filePath); err == nil && !fileInfo.ModTime().Equal(*baseModifiedAt) {
			diskBytes, readErr := os.ReadFile(filePath)
			if readErr != nil {
				return Console{}, readErr
			}
			if string(diskBytes) != text {
				return Console{}, &ConflictError{Text: string(diskBytes), ModifiedAt: fileInfo.ModTime()}
			}
		}
	}
	if err := writeFileAtomic(filePath, []byte(text)); err != nil {
		return Console{}, err
	}
	return store.describe(loadedFolder, entry)
}

// ConsoleChanges are the fields Update can change; nil = keep.
type ConsoleChanges struct {
	Name     *string
	Database *string
}

// Update renames the console (and its file) and/or changes its database.
func (store *Store) Update(consoleID string, changes ConsoleChanges) (Console, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	loadedFolder, entry := store.findByID(consoleID)
	if entry == nil {
		return Console{}, ErrNotFound
	}
	previousFile := entry.File
	previousDatabase := entry.Database
	if changes.Name != nil {
		newName := normalizeName(*changes.Name)
		if err := ValidateName(newName); err != nil {
			return Console{}, err
		}
		if loadedFolder.nameInUse(newName, entry.ID) {
			return Console{}, ErrNameTaken
		}
		if newName != entryName(entry) {
			oldPath, err := store.filePath(loadedFolder.profileID, entry.File)
			if err != nil {
				return Console{}, err
			}
			newPath, err := store.filePath(loadedFolder.profileID, newName+fileExtension)
			if err != nil {
				return Console{}, err
			}
			// a different file that is not tracked yet (same name, other case or created meanwhile)
			if _, statErr := os.Lstat(newPath); statErr == nil && lowerName(newName) != lowerName(entryName(entry)) {
				return Console{}, ErrNameTaken
			}
			if err := os.Rename(oldPath, newPath); err != nil {
				return Console{}, err
			}
			entry.File = newName + fileExtension
		}
	}
	if changes.Database != nil {
		entry.Database = *changes.Database
	}
	if err := store.saveSidecar(loadedFolder); err != nil {
		if entry.File != previousFile {
			oldPath, _ := store.filePath(loadedFolder.profileID, previousFile)
			newPath, _ := store.filePath(loadedFolder.profileID, entry.File)
			_ = os.Rename(newPath, oldPath)
		}
		entry.File = previousFile
		entry.Database = previousDatabase
		return Console{}, err
	}
	return store.describe(loadedFolder, entry)
}

// trashTimestamp is the suffix of trashed items.
func (store *Store) trashTimestamp() string {
	return store.now().UTC().Format("20060102T150405.000000000Z")
}

func (store *Store) trashDirectory() (string, error) {
	trashPath := filepath.Join(store.root, trashFolderName)
	if err := os.MkdirAll(trashPath, 0o700); err != nil {
		return "", err
	}
	return trashPath, nil
}

// Delete moves the console file to <root>/.trash so it can be recovered by hand.
func (store *Store) Delete(consoleID string) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	loadedFolder, entry := store.findByID(consoleID)
	if entry == nil {
		return ErrNotFound
	}
	filePath, err := store.filePath(loadedFolder.profileID, entry.File)
	if err != nil {
		return err
	}
	trashPath, err := store.trashDirectory()
	if err != nil {
		return err
	}
	trashedPath := filepath.Join(trashPath, fmt.Sprintf("%s-%s-%s", store.trashTimestamp(), loadedFolder.profileID, entry.File))
	if err := os.Rename(filePath, trashedPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	now := store.now()
	_ = os.Chtimes(trashedPath, now, now) // the 30 days count from trashing, not from the last edit
	remaining := loadedFolder.entries[:0]
	for _, other := range loadedFolder.entries {
		if other.ID != consoleID {
			remaining = append(remaining, other)
		}
	}
	loadedFolder.entries = remaining
	return store.saveSidecar(loadedFolder)
}

// MoveProfileToTrash moves a deleted connection's whole console folder to
// <root>/.trash/<connection id>-<timestamp>. A connection without consoles is a no-op.
func (store *Store) MoveProfileToTrash(profileID string) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	folderDirectory, err := store.folderPath(profileID)
	if err != nil {
		return err
	}
	delete(store.folders, profileID)
	if _, err := os.Stat(folderDirectory); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	trashPath, err := store.trashDirectory()
	if err != nil {
		return err
	}
	trashedPath := filepath.Join(trashPath, fmt.Sprintf("%s-%s", profileID, store.trashTimestamp()))
	if err := os.Rename(folderDirectory, trashedPath); err != nil {
		return err
	}
	now := store.now()
	_ = os.Chtimes(trashedPath, now, now)
	return nil
}

// PruneTrash removes trash items older than maxAge. It only tidies dbpad's own trash folder.
func (store *Store) PruneTrash(maxAge time.Duration) (int, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	trashPath := filepath.Join(store.root, trashFolderName)
	trashedItems, err := os.ReadDir(trashPath)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := store.now().Add(-maxAge)
	removed := 0
	for _, trashedItem := range trashedItems {
		itemInfo, err := trashedItem.Info()
		if err != nil || !itemInfo.ModTime().Before(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(trashPath, trashedItem.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
