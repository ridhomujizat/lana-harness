package web

import (
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/ridhomujizat/lana-harness/internal/attach"
)

// roomAttachmentFields are the optional non-file form fields of the room
// attachment upload (1B).
var roomAttachmentFields = map[string]bool{
	"new_topic": true,
	"project":   true,
}

// roomAttachmentsResponse is the answer of POST /v1/rooms/{name}/attachments.
type roomAttachmentsResponse struct {
	SessionID   string           `json:"session_id"`
	Created     bool             `json:"created"`
	Attachments []attachmentJSON `json:"attachments"`
}

// stagedRoomAttachment is one uploaded file held until the upload's target
// session is resolved, because the optional form fields may arrive after the
// files.
type stagedRoomAttachment struct {
	name string
	path string
}

// handleRoomAttachments serves POST /v1/rooms/{name}/attachments (1B). It
// stores the files in the room's current web session, creating one when there
// is none or new_topic is true.
func (s *Server) handleRoomAttachments(w http.ResponseWriter, r *http.Request) {
	backend := s.backendOrError(w)
	if backend == nil {
		return
	}
	name := r.PathValue("name")
	room, ok := findRoom(backend, name)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "room_not_found", "room not found")
		return
	}

	fields := map[string]string{}
	staged := make([]stagedRoomAttachment, 0)
	defer func() {
		for _, file := range staged {
			_ = os.Remove(file.path)
		}
	}()
	_, ok = s.readAttachmentUpload(w, r, roomAttachmentFields,
		func(field, value string) {
			if _, exists := fields[field]; !exists {
				fields[field] = value
			}
		},
		func(fileName string, part io.Reader) error {
			file, err := os.CreateTemp("", "lana-room-upload-*")
			if err != nil {
				return err
			}
			path := file.Name()
			written, copyErr := io.Copy(file, io.LimitReader(part, attach.MaxFileBytes+1))
			closeErr := file.Close()
			if copyErr != nil {
				_ = os.Remove(path)
				return copyErr
			}
			if closeErr != nil {
				_ = os.Remove(path)
				return closeErr
			}
			if written > attach.MaxFileBytes {
				_ = os.Remove(path)
				return fmt.Errorf("%s: %w", fileName, attach.ErrTooLarge)
			}
			staged = append(staged, stagedRoomAttachment{name: fileName, path: path})
			return nil
		},
	)
	if !ok {
		return
	}

	newTopic := fields["new_topic"] == "true"
	project := fields["project"]

	state, err := s.roomState(r.Context(), backend, name)
	if err != nil {
		s.writeBackendError(w, "room attachments", err)
		return
	}
	// A room clear only concerns the no-project sessions.
	clearedAt := state.ClearedAt
	if project != "" {
		clearedAt = 0
	}

	unlock := s.lockRoom(name)
	defer unlock()
	sessionID, created, err := s.roomWebSession(r.Context(), backend, room, newTopic, clearedAt, project)
	if err != nil {
		if project != "" && s.writeRoomProjectError(w, err) {
			return
		}
		s.writeBackendError(w, "room attachments", err)
		return
	}

	uploaded := make([]attachmentJSON, 0, len(staged))
	for _, file := range staged {
		handle, openErr := os.Open(file.path)
		if openErr != nil {
			s.writeBackendError(w, "room attachments", openErr)
			return
		}
		info, saveErr := backend.SaveAttachment(r.Context(), sessionID, file.name, handle)
		_ = handle.Close()
		if saveErr != nil {
			s.writeAttachmentSaveError(w, sessionID, file.name, saveErr)
			return
		}
		uploaded = append(uploaded, attachmentJSON{
			Path:      info.Path,
			Name:      info.Name,
			MediaType: info.MediaType,
			Size:      info.Size,
		})
	}
	writeJSON(w, http.StatusOK, roomAttachmentsResponse{
		SessionID:   sessionID,
		Created:     created,
		Attachments: uploaded,
	})
}
