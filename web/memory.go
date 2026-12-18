package web

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

const memoryBodyLimit = 64 << 10

func (s *Server) registerMemoryRoutes() {
	s.Handle("GET /v1/memory", http.HandlerFunc(s.handleGetMemoryOverview))
	s.Handle("PUT /v1/memory/about", http.HandlerFunc(s.handlePutAboutYou))
	s.Handle("GET /v1/memory/agents/{name}", http.HandlerFunc(s.handleGetAgentMemory))
	s.Handle("PUT /v1/memory/agents/{name}", http.HandlerFunc(s.handlePutAgentMemory))
	s.Handle("POST /v1/memory/promote", http.HandlerFunc(s.handlePromoteAgentMemory))
	s.Handle("GET /v1/memory/review", http.HandlerFunc(s.handleReviewUserMemory))
	s.Handle("POST /v1/memory/review/preview", http.HandlerFunc(s.handlePreviewMemoryCleanup))
	s.Handle("POST /v1/memory/review/apply", http.HandlerFunc(s.handleApplyMemoryCleanup))
	s.Handle("POST /v1/memory/review/restore", http.HandlerFunc(s.handleRestoreMemoryBackup))
}

type aboutYouPayload struct {
	Content          string `json:"content"`
	Characters       int    `json:"characters"`
	Limit            int    `json:"limit"`
	Version          string `json:"version"`
	LegacyDelimiters bool   `json:"legacy_delimiters"`
}

type agentMemorySummary struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	MemoryCount int    `json:"memory_count"`
	Characters  int    `json:"characters"`
	Limit       int    `json:"limit"`
}

type memoryOverviewResponse struct {
	AboutYou aboutYouPayload        `json:"about_you"`
	Agents   []agentMemorySummary   `json:"agents"`
	Backups  []agenthome.BackupInfo `json:"backups"`
}

type memoryEntryPayload struct {
	ID      int    `json:"id"`
	Content string `json:"content"`
}

type agentMemoryDetailResponse struct {
	Name        string               `json:"name"`
	DisplayName string               `json:"display_name"`
	Version     string               `json:"version"`
	Characters  int                  `json:"characters"`
	Limit       int                  `json:"limit"`
	Entries     []memoryEntryPayload `json:"entries"`
}

func (s *Server) agentDisplayNames(r *http.Request) map[string]string {
	names := map[string]string{}
	for name, meta := range s.roomAgentMeta(r.Context()) {
		if dn := strings.TrimSpace(meta.displayName); dn != "" {
			names[name] = dn
		}
	}
	return names
}

func displayNameFor(names map[string]string, agentName string) string {
	if dn := names[agentName]; dn != "" {
		return dn
	}
	return agentName
}

func toMemoryEntries(entries []string) []memoryEntryPayload {
	out := make([]memoryEntryPayload, 0, len(entries))
	for i, text := range entries {
		out = append(out, memoryEntryPayload{ID: i + 1, Content: text})
	}
	return out
}

func (s *Server) handleGetMemoryOverview(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	home := store.SettingsHome()
	userPath := agenthome.SharedUser(home)
	userData, err := readAgentFile(userPath)
	if err != nil {
		s.logger.Error("web: read shared user memory", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	raw := string(userData)
	display := agenthome.FormatUserMarkdownForEditor(raw)

	displayNames := s.agentDisplayNames(r)
	agentNames := append([]string(nil), store.AgentNames()...)
	sort.Strings(agentNames)
	agents := make([]agentMemorySummary, 0, len(agentNames))
	for _, name := range agentNames {
		if !agenthome.ValidName(name) {
			continue
		}
		entries, err := agenthome.ReadEntries(agenthome.Paths(home, name).Memory)
		if err != nil {
			s.logger.Warn("web: read agent memory summary", "agent", name, "error", err)
			continue
		}
		agents = append(agents, agentMemorySummary{
			Name:        name,
			DisplayName: displayNameFor(displayNames, name),
			MemoryCount: len(entries),
			Characters:  agenthome.Size(entries),
			Limit:       agenthome.MemoryLimit,
		})
	}
	backups, err := agenthome.ListUserMemoryBackups(home)
	if err != nil {
		s.logger.Warn("web: list memory backups", "error", err)
		backups = nil
	}
	if backups == nil {
		backups = []agenthome.BackupInfo{}
	}

	writeJSON(w, http.StatusOK, memoryOverviewResponse{
		AboutYou: aboutYouPayload{
			Content:          display,
			Characters:       utf8.RuneCountInString(display),
			Limit:            agenthome.UserLimit,
			Version:          fileVersion(userData),
			LegacyDelimiters: agenthome.HasLegacySeparator(raw),
		},
		Agents:  agents,
		Backups: backups,
	})
}

type putAboutYouRequest struct {
	Content         string `json:"content"`
	ExpectedVersion string `json:"expected_version"`
}

type putAboutYouResponse struct {
	Version    string `json:"version"`
	Characters int    `json:"characters"`
	Limit      int    `json:"limit"`
}

func (s *Server) handlePutAboutYou(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	var body putAboutYouRequest
	if !decodeJSONObject(w, r, memoryBodyLimit, &body) {
		return
	}
	if agenthome.HasLegacySeparator(body.Content) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "About you must not contain internal § delimiter lines")
		return
	}
	characters := utf8.RuneCountInString(body.Content)
	if characters > agenthome.UserLimit {
		writeAPIErrorDetails(w, http.StatusUnprocessableEntity, "over_limit", "About you exceeds the character limit", []map[string]any{
			{"characters": characters, "limit": agenthome.UserLimit},
		})
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	userPath := agenthome.SharedUser(store.SettingsHome())
	unlock, err := agenthome.LockEntries(userPath)
	if err != nil {
		s.logger.Error("web: lock About you", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	defer unlock()

	current, err := readAgentFile(userPath)
	if err != nil {
		s.logger.Error("web: read About you before save", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	version := fileVersion(current)
	if body.ExpectedVersion != version {
		writeAPIError(w, http.StatusConflict, "stale_version", "About you changed since it was loaded")
		return
	}
	if string(current) == body.Content {
		writeJSON(w, http.StatusOK, putAboutYouResponse{
			Version:    version,
			Characters: characters,
			Limit:      agenthome.UserLimit,
		})
		return
	}
	if err := os.MkdirAll(filepath.Dir(userPath), 0o700); err != nil {
		s.logger.Error("web: create About you directory", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if err := webfiles.AtomicWriteMode(userPath, []byte(body.Content), 0o600); err != nil {
		s.logger.Error("web: write About you", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	version = fileVersion([]byte(body.Content))
	s.auditSave("memory_about", userPath, "", nil)
	writeJSON(w, http.StatusOK, putAboutYouResponse{
		Version:    version,
		Characters: characters,
		Limit:      agenthome.UserLimit,
	})
}

func (s *Server) handleGetAgentMemory(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if !agenthome.ValidName(name) || !containsString(store.AgentNames(), name) {
		writeAPIError(w, http.StatusNotFound, "not_found", "agent memory is not available")
		return
	}
	memPath := agenthome.Paths(store.SettingsHome(), name).Memory
	data, err := readAgentFile(memPath)
	if err != nil {
		s.logger.Error("web: read agent memory", "agent", name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	entries := agenthome.Parse(string(data))
	displayNames := s.agentDisplayNames(r)
	writeJSON(w, http.StatusOK, agentMemoryDetailResponse{
		Name:        name,
		DisplayName: displayNameFor(displayNames, name),
		Version:     fileVersion(data),
		Characters:  agenthome.Size(entries),
		Limit:       agenthome.MemoryLimit,
		Entries:     toMemoryEntries(entries),
	})
}

type putAgentMemoryRequest struct {
	Entries         []string `json:"entries"`
	ExpectedVersion string   `json:"expected_version"`
}

func (s *Server) handlePutAgentMemory(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	name := r.PathValue("name")
	if !agenthome.ValidName(name) || !containsString(store.AgentNames(), name) {
		writeAPIError(w, http.StatusNotFound, "not_found", "agent memory is not available")
		return
	}
	var body putAgentMemoryRequest
	if !decodeJSONObject(w, r, memoryBodyLimit, &body) {
		return
	}
	cleaned := make([]string, 0, len(body.Entries))
	for i, raw := range body.Entries {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("memory entry %d cannot be empty", i+1))
			return
		}
		if agenthome.HasLegacySeparator(entry) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("memory entry %d must not contain a %s line", i+1, agenthome.Separator))
			return
		}
		cleaned = append(cleaned, entry)
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	memPath := agenthome.Paths(store.SettingsHome(), name).Memory
	unlock, err := agenthome.LockEntries(memPath)
	if err != nil {
		s.logger.Error("web: lock agent memory", "agent", name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	defer unlock()

	current, err := readAgentFile(memPath)
	if err != nil {
		s.logger.Error("web: read agent memory before save", "agent", name, "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	version := fileVersion(current)
	if body.ExpectedVersion != version {
		writeAPIError(w, http.StatusConflict, "stale_version", "agent memory changed since it was loaded")
		return
	}

	nextSize := agenthome.Size(cleaned)
	currentSize := agenthome.Size(agenthome.Parse(string(current)))
	if nextSize > agenthome.MemoryLimit && nextSize > currentSize {
		writeAPIErrorDetails(w, http.StatusUnprocessableEntity, "over_limit", "agent memory exceeds its character limit", []map[string]any{
			{"characters": nextSize, "limit": agenthome.MemoryLimit},
		})
		return
	}

	joined := agenthome.Join(cleaned)
	if joined != "" {
		joined += "\n"
	}
	nextBytes := []byte(joined)
	if string(current) != string(nextBytes) {
		if err := os.MkdirAll(filepath.Dir(memPath), 0o700); err != nil {
			s.logger.Error("web: create agent memory directory", "agent", name, "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		if err := webfiles.AtomicWriteMode(memPath, nextBytes, 0o600); err != nil {
			s.logger.Error("web: write agent memory", "agent", name, "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
			return
		}
		version = fileVersion(nextBytes)
		s.auditSave("memory_agent", memPath, "", nil)
	}

	displayNames := s.agentDisplayNames(r)
	writeJSON(w, http.StatusOK, agentMemoryDetailResponse{
		Name:        name,
		DisplayName: displayNameFor(displayNames, name),
		Version:     version,
		Characters:  nextSize,
		Limit:       agenthome.MemoryLimit,
		Entries:     toMemoryEntries(cleaned),
	})
}

type promoteMemoryRequest struct {
	Agent                string `json:"agent"`
	EntryID              int    `json:"entry_id"`
	ExpectedAgentVersion string `json:"expected_agent_version"`
	ExpectedAboutVersion string `json:"expected_about_version"`
	RemoveFromAgent      bool   `json:"remove_from_agent"`
}

type promoteMemoryResponse struct {
	AboutVersion   string               `json:"about_version"`
	AboutContent   string               `json:"about_content"`
	AboutChars     int                  `json:"about_characters"`
	AgentVersion   string               `json:"agent_version"`
	AgentEntries   []memoryEntryPayload `json:"agent_entries"`
	AgentChars     int                  `json:"agent_characters"`
	AlreadyInAbout bool                 `json:"already_in_about"`
}

func (s *Server) handlePromoteAgentMemory(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	var body promoteMemoryRequest
	if !decodeJSONObject(w, r, memoryBodyLimit, &body) {
		return
	}
	if !agenthome.ValidName(body.Agent) || !containsString(store.AgentNames(), body.Agent) {
		writeAPIError(w, http.StatusNotFound, "not_found", "agent memory is not available")
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	res, err := agenthome.PromoteAgentMemoryToUser(
		store.SettingsHome(),
		body.Agent,
		body.EntryID,
		body.ExpectedAgentVersion,
		body.ExpectedAboutVersion,
		body.RemoveFromAgent,
	)
	if err != nil {
		var applyErr *agenthome.ApplyError
		switch {
		case errors.Is(err, agenthome.ErrStaleVersion):
			writeAPIError(w, http.StatusConflict, "stale_version", "memory changed since it was loaded")
		case errors.Is(err, agenthome.ErrSecretInMemory):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		case errors.As(err, &applyErr) && applyErr.Kind == agenthome.ErrOverLimit:
			writeAPIErrorDetails(w, http.StatusUnprocessableEntity, "over_limit", "About you would exceed its character limit", []map[string]any{
				{"characters": applyErr.Size, "limit": applyErr.Limit},
			})
		case errors.As(err, &applyErr) && applyErr.Kind == agenthome.ErrNoMatch:
			writeAPIError(w, http.StatusNotFound, "not_found", "memory entry was not found")
		case errors.As(err, &applyErr):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", applyErr.Error())
		default:
			s.logger.Error("web: promote agent memory", "agent", body.Agent, "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		}
		return
	}
	s.auditSave("memory_promote", agenthome.SharedUser(store.SettingsHome()), "", nil)
	writeJSON(w, http.StatusOK, promoteMemoryResponse{
		AboutVersion:   res.AboutVersion,
		AboutContent:   res.AboutContent,
		AboutChars:     res.AboutChars,
		AgentVersion:   res.AgentVersion,
		AgentEntries:   toMemoryEntries(res.AgentEntries),
		AgentChars:     res.AgentChars,
		AlreadyInAbout: res.AlreadyInAbout,
	})
}

type reviewMemoryResponse struct {
	agenthome.ReviewPlan
	Backups []agenthome.BackupInfo `json:"backups"`
}

func (s *Server) handleReviewUserMemory(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	home := store.SettingsHome()
	plan, err := agenthome.ReviewUserMemory(home)
	if err != nil {
		s.logger.Error("web: review shared memory", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	backups, err := agenthome.ListUserMemoryBackups(home)
	if err != nil || backups == nil {
		backups = []agenthome.BackupInfo{}
	}
	writeJSON(w, http.StatusOK, reviewMemoryResponse{
		ReviewPlan: plan,
		Backups:    backups,
	})
}

type previewCleanupRequest struct {
	Decisions []agenthome.ReviewDecision `json:"decisions"`
}

func (s *Server) handlePreviewMemoryCleanup(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	var body previewCleanupRequest
	if !decodeJSONObject(w, r, memoryBodyLimit, &body) {
		return
	}
	preview, err := agenthome.PreviewUserMemoryCleanup(store.SettingsHome(), store.AgentNames(), body.Decisions)
	if err != nil {
		s.logger.Error("web: preview memory cleanup", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	if preview.Moved == nil {
		preview.Moved = map[string][]string{}
	}
	writeJSON(w, http.StatusOK, preview)
}

type applyCleanupRequest struct {
	ExpectedVersion string                     `json:"expected_version"`
	Confirm         bool                       `json:"confirm"`
	Decisions       []agenthome.ReviewDecision `json:"decisions"`
}

func (s *Server) handleApplyMemoryCleanup(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	var body applyCleanupRequest
	if !decodeJSONObject(w, r, memoryBodyLimit, &body) {
		return
	}
	if !body.Confirm {
		writeAPIError(w, http.StatusBadRequest, "confirmation_required", agenthome.ErrConfirmationMissing.Error())
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	res, err := agenthome.ApplyUserMemoryCleanup(
		store.SettingsHome(),
		store.AgentNames(),
		body.ExpectedVersion,
		body.Confirm,
		body.Decisions,
	)
	if err != nil {
		switch {
		case errors.Is(err, agenthome.ErrStaleVersion):
			writeAPIError(w, http.StatusConflict, "stale_version", "About you changed since the review was loaded")
		case errors.Is(err, agenthome.ErrConfirmationMissing):
			writeAPIError(w, http.StatusBadRequest, "confirmation_required", err.Error())
		case errors.Is(err, agenthome.ErrTargetAgentRequired), errors.Is(err, agenthome.ErrUnknownAgent):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		default:
			var applyErr *agenthome.ApplyError
			if errors.As(err, &applyErr) && applyErr.Kind == agenthome.ErrOverLimit {
				writeAPIError(w, http.StatusUnprocessableEntity, "over_limit", err.Error())
				return
			}
			// Never log sensitive entry contents; log only high-level cleanup error.
			s.logger.Warn("web: apply memory cleanup rejected", "error", err.Error())
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}
	s.auditSave("memory_cleanup", agenthome.SharedUser(store.SettingsHome()), "", nil)
	writeJSON(w, http.StatusOK, res)
}

type restoreBackupRequest struct {
	Backup          string `json:"backup"`
	ExpectedVersion string `json:"expected_version"`
}

type restoreBackupResponse struct {
	Version string `json:"version"`
	Backup  string `json:"backup"`
}

func (s *Server) handleRestoreMemoryBackup(w http.ResponseWriter, r *http.Request) {
	store := s.agentFileStoreOrError(w)
	if store == nil {
		return
	}
	var body restoreBackupRequest
	if !decodeJSONObject(w, r, memoryBodyLimit, &body) {
		return
	}

	configWriteMu.Lock()
	defer configWriteMu.Unlock()

	version, err := agenthome.RestoreUserMemoryBackup(store.SettingsHome(), body.Backup, body.ExpectedVersion)
	if err != nil {
		switch {
		case errors.Is(err, agenthome.ErrInvalidBackupName):
			writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error())
		case errors.Is(err, os.ErrNotExist):
			writeAPIError(w, http.StatusNotFound, "not_found", "backup was not found")
		case errors.Is(err, agenthome.ErrStaleVersion):
			writeAPIError(w, http.StatusConflict, "stale_version", "About you changed since it was loaded")
		default:
			s.logger.Error("web: restore memory backup", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		}
		return
	}
	s.auditSave("memory_restore", agenthome.SharedUser(store.SettingsHome()), "", nil)
	writeJSON(w, http.StatusOK, restoreBackupResponse{
		Version: version,
		Backup:  body.Backup,
	})
}
