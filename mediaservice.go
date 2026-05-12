package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type MediaService struct {
	mu             sync.RWMutex
	tokens         map[string]string
	playlist       []MediaItem
	current        string
	events         *application.EventManager
	baseURL        string
	server         *http.Server
	compatMu       sync.Mutex
	compatibility  map[string]string
	compatCacheDir string
}

type MediaItem struct {
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Size      int64     `json:"size"`
	Modified  time.Time `json:"modified"`
	Extension string    `json:"extension"`
}

type AppState struct {
	Playlist []MediaItem `json:"playlist"`
	Current  *MediaItem  `json:"current,omitempty"`
}

type ContextCommand struct {
	Command string `json:"command"`
	Path    string `json:"path,omitempty"`
}

func NewMediaService() *MediaService {
	return &MediaService{
		tokens:        make(map[string]string),
		compatibility: make(map[string]string),
	}
}

func (m *MediaService) setEvents(events *application.EventManager) {
	m.events = events
}

func (m *MediaService) ServiceStartup(_ context.Context, _ application.ServiceOptions) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("start media server: %w", err)
	}

	mux := http.NewServeMux()
	mux.Handle("/media", m)
	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	m.mu.Lock()
	m.baseURL = "http://" + listener.Addr().String()
	m.server = server
	m.mu.Unlock()

	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("media server stopped unexpectedly: %v", err)
		}
	}()
	return nil
}

func (m *MediaService) ServiceShutdown() error {
	m.mu.RLock()
	server := m.server
	m.mu.RUnlock()
	if server == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return server.Shutdown(ctx)
}

func (m *MediaService) State() AppState {
	m.mu.RLock()
	defer m.mu.RUnlock()

	state := AppState{
		Playlist: clonePlaylist(m.playlist),
	}
	if item, ok := m.itemByPathLocked(m.current); ok {
		copy := item
		state.Current = &copy
	}
	return state
}

func (m *MediaService) LoadDirectory(path string) ([]MediaItem, error) {
	root := expandHome(path)
	stat, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("open library: %w", err)
	}
	if !stat.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}

	items := make([]MediaItem, 0, 16)
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			name := entry.Name()
			if strings.HasPrefix(name, ".") && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !isVideoFile(path) {
			return nil
		}
		item, err := m.newMediaItem(path)
		if err == nil {
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan library: %w", err)
	}

	sort.Slice(items, func(i, j int) bool {
		return naturalLess(items[i].Name, items[j].Name)
	})

	m.mu.Lock()
	m.playlist = clonePlaylist(items)
	if len(items) > 0 {
		m.current = items[0].Path
	} else {
		m.current = ""
	}
	result := clonePlaylist(m.playlist)
	m.mu.Unlock()

	m.emitPlaylist()
	if len(result) > 0 {
		m.emitCurrent(result[0])
	}
	return result, nil
}

func (m *MediaService) OpenPaths(paths []string) ([]MediaItem, error) {
	items := make([]MediaItem, 0, len(paths))
	for _, raw := range paths {
		path := expandHome(raw)
		stat, err := os.Stat(path)
		if err != nil {
			continue
		}
		if stat.IsDir() {
			dirItems, err := m.collectDirectory(path)
			if err == nil {
				items = append(items, dirItems...)
			}
			continue
		}
		if !isVideoFile(path) {
			continue
		}
		item, err := m.newMediaItem(path)
		if err == nil {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no supported video files found")
	}

	sort.SliceStable(items, func(i, j int) bool {
		if filepath.Dir(items[i].Path) == filepath.Dir(items[j].Path) {
			return naturalLess(items[i].Name, items[j].Name)
		}
		return items[i].Path < items[j].Path
	})

	m.mu.Lock()
	m.playlist = clonePlaylist(items)
	m.current = items[0].Path
	result := clonePlaylist(m.playlist)
	m.mu.Unlock()

	m.emitPlaylist()
	m.emitCurrent(result[0])
	return result, nil
}

func (m *MediaService) SetCurrent(path string) (*MediaItem, error) {
	path = expandHome(path)
	m.mu.Lock()
	defer m.mu.Unlock()

	item, ok := m.itemByPathLocked(path)
	if !ok {
		return nil, fmt.Errorf("video is not in playlist: %s", path)
	}
	m.current = item.Path
	copy := item
	go m.emitCurrent(copy)
	return &copy, nil
}

func (m *MediaService) Reveal(path string) error {
	path = expandHome(path)
	if path == "" {
		m.mu.RLock()
		path = m.current
		m.mu.RUnlock()
	}
	if path == "" {
		return errors.New("no video selected")
	}
	return application.Get().Env.OpenFileManager(path, true)
}

func (m *MediaService) HandleContextCommand(command ContextCommand) error {
	switch command.Command {
	case "open-files":
		m.emitCommand("open-files")
	case "reveal":
		return m.Reveal(command.Path)
	case "pause-toggle":
		m.emitCommand("toggle-pause")
	case "mute-toggle":
		m.emitCommand("toggle-mute")
	case "fit-cover":
		m.emitCommand("fit-cover")
	case "fit-contain":
		m.emitCommand("fit-contain")
	case "next":
		m.emitCommand("next")
	case "previous":
		m.emitCommand("previous")
	case "fullscreen":
		if win, ok := application.Get().Window.GetByName("main"); ok {
			win.ToggleFullscreen()
		}
	case "minimise":
		if win, ok := application.Get().Window.GetByName("main"); ok {
			win.Minimise()
		}
	case "close":
		application.Get().Quit()
	}
	return nil
}

func (m *MediaService) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	rw.Header().Set("Access-Control-Allow-Origin", "*")
	rw.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	rw.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
	if req.Method == http.MethodOptions {
		rw.WriteHeader(http.StatusNoContent)
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	token := req.URL.Query().Get("id")
	if token == "" {
		http.NotFound(rw, req)
		return
	}

	m.mu.RLock()
	path := m.tokens[token]
	m.mu.RUnlock()
	if path == "" {
		http.NotFound(rw, req)
		return
	}

	servePath := m.compatibleMediaPath(path)

	file, err := os.Open(servePath)
	if err != nil {
		http.Error(rw, "media not available", http.StatusNotFound)
		return
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil || stat.IsDir() {
		http.Error(rw, "media not available", http.StatusNotFound)
		return
	}

	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(servePath)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	rw.Header().Set("Content-Type", contentType)
	rw.Header().Set("Accept-Ranges", "bytes")
	rw.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(rw, req, filepath.Base(path), stat.ModTime(), file)
}

func (m *MediaService) compatibleMediaPath(path string) string {
	if !mayNeedHVC1Compatibility(path) {
		return path
	}

	stat, err := os.Stat(path)
	if err != nil || stat.IsDir() {
		return path
	}

	key := compatibilityCacheKey(path, stat)

	m.compatMu.Lock()
	if cached, ok := m.compatibility[key]; ok {
		m.compatMu.Unlock()
		return cached
	}
	defer m.compatMu.Unlock()

	cachePath, err := m.compatibilityCachePath(key)
	if err != nil {
		log.Printf("cannot prepare HEVC compatibility cache: %v", err)
		m.compatibility[key] = path
		return path
	}
	if fileExists(cachePath) {
		m.compatibility[key] = cachePath
		return cachePath
	}

	offsets, err := hev1SampleEntryOffsets(path)
	if err != nil {
		log.Printf("cannot inspect MP4 boxes for %q: %v", path, err)
		m.compatibility[key] = path
		return path
	}
	if len(offsets) == 0 {
		m.compatibility[key] = path
		return path
	}

	tmpPath := cachePath + "." + randomToken() + ".tmp"
	if err := copyWithHVC1SampleEntries(path, tmpPath, offsets); err != nil {
		_ = os.Remove(tmpPath)
		log.Printf("cannot create HEVC compatibility copy for %q: %v", path, err)
		m.compatibility[key] = path
		return path
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		_ = os.Remove(tmpPath)
		log.Printf("cannot install HEVC compatibility copy for %q: %v", path, err)
		m.compatibility[key] = path
		return path
	}

	m.compatibility[key] = cachePath
	return cachePath
}

func (m *MediaService) compatibilityCachePath(key string) (string, error) {
	if m.compatCacheDir == "" {
		root, err := os.UserCacheDir()
		if err != nil {
			root = os.TempDir()
		}
		m.compatCacheDir = filepath.Join(root, "VibeScreen", "hevc-hvc1")
	}
	if err := os.MkdirAll(m.compatCacheDir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(m.compatCacheDir, key+".mp4"), nil
}

func (m *MediaService) collectDirectory(root string) ([]MediaItem, error) {
	items := make([]MediaItem, 0, 16)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			name := entry.Name()
			if strings.HasPrefix(name, ".") && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !isVideoFile(path) {
			return nil
		}
		item, err := m.newMediaItem(path)
		if err == nil {
			items = append(items, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		return naturalLess(items[i].Name, items[j].Name)
	})
	return items, nil
}

func (m *MediaService) newMediaItem(path string) (MediaItem, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return MediaItem{}, err
	}
	stat, err := os.Stat(absolute)
	if err != nil {
		return MediaItem{}, err
	}
	token := randomToken()

	m.mu.Lock()
	m.tokens[token] = absolute
	baseURL := m.baseURL
	m.mu.Unlock()
	if baseURL == "" {
		baseURL = ""
	}

	return MediaItem{
		Path:      absolute,
		Name:      filepath.Base(absolute),
		URL:       baseURL + "/media?id=" + token,
		Size:      stat.Size(),
		Modified:  stat.ModTime(),
		Extension: strings.ToLower(strings.TrimPrefix(filepath.Ext(absolute), ".")),
	}, nil
}

func (m *MediaService) itemByPathLocked(path string) (MediaItem, bool) {
	for _, item := range m.playlist {
		if item.Path == path {
			return item, true
		}
	}
	return MediaItem{}, false
}

func (m *MediaService) emitPlaylist() {
	if m.events == nil {
		return
	}
	m.mu.RLock()
	playlist := clonePlaylist(m.playlist)
	m.mu.RUnlock()
	m.events.Emit("playlist-changed", playlist)
}

func (m *MediaService) emitCurrent(item MediaItem) {
	if m.events != nil {
		m.events.Emit("media-selected", item)
	}
}

func (m *MediaService) emitCommand(command string) {
	if m.events != nil {
		m.events.Emit("player-command", command)
	}
}

func clonePlaylist(in []MediaItem) []MediaItem {
	out := make([]MediaItem, len(in))
	copy(out, in)
	return out
}

func isVideoFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".avi", ".wmv", ".flv", ".f4v", ".mpeg", ".mpg", ".m2ts", ".mts", ".ts", ".3gp", ".ogv":
		return true
	default:
		return false
	}
}

func mayNeedHVC1Compatibility(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".mp4" || ext == ".m4v" || ext == ".mov"
}

func compatibilityCacheKey(path string, stat os.FileInfo) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d", path, stat.Size(), stat.ModTime().UnixNano())))
	return hex.EncodeToString(sum[:16])
}

func fileExists(path string) bool {
	stat, err := os.Stat(path)
	return err == nil && !stat.IsDir()
}

type mp4Box struct {
	start      int64
	end        int64
	dataStart  int64
	typeOffset int64
	boxType    string
}

func hev1SampleEntryOffsets(path string) ([]int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}

	var offsets []int64
	if err := parseMP4Boxes(file, 0, stat.Size(), 0, &offsets); err != nil {
		return nil, err
	}
	return offsets, nil
}

func parseMP4Boxes(reader io.ReaderAt, start, end int64, depth int, offsets *[]int64) error {
	if depth > 16 {
		return nil
	}

	for cursor := start; cursor+8 <= end; {
		box, ok, err := readMP4Box(reader, cursor, end)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}

		switch box.boxType {
		case "stsd":
			if err := parseSampleDescription(reader, box, offsets); err != nil {
				return err
			}
		default:
			if isMP4Container(box.boxType) {
				childStart := box.dataStart
				if box.boxType == "meta" && childStart+4 <= box.end {
					childStart += 4
				}
				if err := parseMP4Boxes(reader, childStart, box.end, depth+1, offsets); err != nil {
					return err
				}
			}
		}

		if box.end <= cursor {
			return nil
		}
		cursor = box.end
	}
	return nil
}

func readMP4Box(reader io.ReaderAt, start, limit int64) (mp4Box, bool, error) {
	if limit-start < 8 {
		return mp4Box{}, false, nil
	}

	var header [16]byte
	if err := readAt(reader, start, header[:8]); err != nil {
		return mp4Box{}, false, err
	}

	size32 := binary.BigEndian.Uint32(header[:4])
	boxType := string(header[4:8])
	headerSize := int64(8)
	var size int64

	switch size32 {
	case 0:
		size = limit - start
	case 1:
		if limit-start < 16 {
			return mp4Box{}, false, io.ErrUnexpectedEOF
		}
		if err := readAt(reader, start+8, header[8:16]); err != nil {
			return mp4Box{}, false, err
		}
		largeSize := binary.BigEndian.Uint64(header[8:16])
		if largeSize > uint64(^uint64(0)>>1) {
			return mp4Box{}, false, fmt.Errorf("MP4 box %q is too large", boxType)
		}
		size = int64(largeSize)
		headerSize = 16
	default:
		size = int64(size32)
	}

	if boxType == "uuid" {
		headerSize += 16
	}
	if size < headerSize {
		return mp4Box{}, false, fmt.Errorf("invalid MP4 box %q at offset %d", boxType, start)
	}
	end := start + size
	if end < start || end > limit {
		return mp4Box{}, false, fmt.Errorf("MP4 box %q at offset %d exceeds parent bounds", boxType, start)
	}

	return mp4Box{
		start:      start,
		end:        end,
		dataStart:  start + headerSize,
		typeOffset: start + 4,
		boxType:    boxType,
	}, true, nil
}

func parseSampleDescription(reader io.ReaderAt, box mp4Box, offsets *[]int64) error {
	if box.end-box.dataStart < 8 {
		return nil
	}

	var header [8]byte
	if err := readAt(reader, box.dataStart, header[:]); err != nil {
		return err
	}

	entryCount := binary.BigEndian.Uint32(header[4:8])
	cursor := box.dataStart + 8
	for i := uint32(0); i < entryCount && cursor+8 <= box.end; i++ {
		entry, ok, err := readMP4Box(reader, cursor, box.end)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if entry.boxType == "hev1" {
			*offsets = append(*offsets, entry.typeOffset)
		}
		cursor = entry.end
	}
	return nil
}

func isMP4Container(boxType string) bool {
	switch boxType {
	case "moov", "trak", "mdia", "minf", "stbl", "edts", "dinf", "udta", "moof", "traf", "mvex", "meta", "ilst", "tref", "ipro", "sinf", "schi":
		return true
	default:
		return false
	}
}

func copyWithHVC1SampleEntries(source, destination string, offsets []int64) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	stat, err := input.Stat()
	if err != nil {
		return err
	}

	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer output.Close()

	if _, err := io.Copy(output, input); err != nil {
		return err
	}
	for _, offset := range offsets {
		if offset < 0 || offset+4 > stat.Size() {
			return fmt.Errorf("invalid HEVC sample entry offset %d", offset)
		}
		if _, err := output.WriteAt([]byte("hvc1"), offset); err != nil {
			return err
		}
	}
	return os.Chtimes(destination, stat.ModTime(), stat.ModTime())
}

func readAt(reader io.ReaderAt, offset int64, data []byte) error {
	n, err := reader.ReadAt(data, offset)
	if n == len(data) {
		return nil
	}
	if err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func expandHome(path string) string {
	if path == "" {
		return ""
	}
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func randomToken() string {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(data[:])
}

func naturalLess(a, b string) bool {
	a = strings.ToLower(a)
	b = strings.ToLower(b)
	return a < b
}
