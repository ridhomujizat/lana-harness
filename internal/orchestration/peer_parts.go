package orchestration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A large copy between laptops goes on where it broke off. Each side keeps the
// part that it has. A checksum over the whole file decides whether it is right.

const (
	partSuffix   = "-part"
	bundleSuffix = "-bundle"
	stalledTries = 10 // tries in a row that bring nothing new
)

// FilePart says which bytes of a file a transfer carries.
type FilePart struct {
	Offset int64
	Size   int64  // of the whole file
	Digest string // SHA-256 of the whole file; empty from a laptop with an older Lana
}

var hexDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (r *RemoteExecutor) partFile(area, attempt, digest string) string {
	return filepath.Join(area, attempt+partSuffix, digest)
}

// ReceivedPart tells a peer how much of a file is here already.
func (r *RemoteExecutor) ReceivedPart(_ context.Context, peer, project, attempt, digest string, allowInbound bool) (int64, error) {
	if !allowInbound {
		return 0, errInboundOff()
	}
	area, err := r.linkedArea(peer, project)
	if err != nil {
		return 0, err
	}
	if !safeComponent(attempt) || !hexDigest.MatchString(digest) {
		return 0, codedErr(ErrInvalidInput, "invalid_request", "invalid attempt or file", nil)
	}
	st, err := os.Lstat(r.partFile(area, attempt, digest))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// savePart adds the body to what is here of a file. It returns the path only
// when the file is complete and its checksum is right.
func (r *RemoteExecutor) savePart(area, attempt string, p FilePart, body io.Reader, limit int64) (string, error) {
	if p.Digest == "" {
		return saveBundle(body, limit)
	}
	if p.Size > limit {
		return "", bundleTooLarge(limit)
	}
	if !hexDigest.MatchString(p.Digest) || p.Size <= 0 || p.Offset < 0 || p.Offset > p.Size {
		return "", codedErr(ErrInvalidInput, "invalid_request", "invalid part of a file", nil)
	}
	path := r.partFile(area, attempt, p.Digest)
	if _, busy := r.parts.LoadOrStore(path, true); busy {
		return "", errPartMoved
	}
	defer r.parts.Delete(path)
	if err := privateDir(filepath.Dir(path)); err != nil {
		return "", err
	}
	if n, err := appendPart(path, p.Offset, body, p.Size); err != nil {
		return "", err
	} else if n < p.Size {
		return "", io.ErrUnexpectedEOF
	}
	digest, err := sumFile(path)
	if err == nil && digest != p.Digest {
		err = codedErr(ErrInvalidInput, "invalid_checksum", "the file changed on its way to the other laptop", nil)
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

var errPartMoved = &CodedError{Err: ErrControlConflict, Code: "part_moved", Message: "the other laptop has another part of this file"}

// appendPart writes body at offset and keeps what arrived when the body breaks
// off. It returns the size of the file.
func appendPart(path string, offset int64, body io.Reader, limit int64) (int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	if offset == 0 {
		err = f.Truncate(0)
	} else if st, serr := f.Stat(); serr != nil || st.Size() != offset {
		err = errors.Join(serr, errPartMoved)
	}
	if err != nil {
		return 0, err
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(body, limit-offset+1))
	if err == nil && offset+n > limit {
		_ = os.Remove(path)
		err = bundleTooLarge(limit)
	}
	return offset + n, errors.Join(err, f.Close())
}

// dropPart removes a received file, and its folder when that is empty.
func dropPart(path string) {
	_ = os.Remove(path)
	if dir := filepath.Dir(path); strings.HasSuffix(dir, partSuffix) {
		_ = os.Remove(dir)
	}
}

func sumFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

// moveFile puts a finished file in place, also from another disk.
func moveFile(from, to string) error {
	if os.Rename(from, to) == nil {
		return nil
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := os.CreateTemp(filepath.Dir(to), ".pending-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(dst.Name()) }()
	_, err = io.Copy(dst, src)
	if err = errors.Join(err, dst.Close()); err != nil {
		return err
	}
	return os.Rename(dst.Name(), to)
}

// sendPart sends a file to the other laptop and goes on after the link broke.
// Only the bytes that are missing there go again.
func (l *linkedLaptop) sendPart(ctx context.Context, peers CommitTransport, project string, f *os.File, send func(FilePart, io.Reader) error) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	digest, err := sumFile(f.Name())
	if err != nil {
		return err
	}
	part, stalled := FilePart{Size: st.Size(), Digest: digest}, 0
	for {
		if _, err := f.Seek(part.Offset, io.SeekStart); err != nil {
			return err
		}
		if err = send(part, f); err == nil {
			return nil
		}
		var ce *CodedError
		if errors.As(err, &ce) && ce.Code != errPartMoved.Code {
			return err // The other laptop answered no.
		}
		if stalled++; stalled > stalledTries || l.canceling(ctx) || !sleep(ctx, l.svc.linkPoll) {
			return err
		}
		n, rerr := peers.ReceivedPart(ctx, l.att.DeviceID, project, l.att.ID, digest)
		if rerr != nil {
			n = 0 // An older Lana starts again.
		}
		if n > part.Offset {
			stalled = 0
		}
		part.Offset = min(n, part.Size)
	}
}

// fetchCommits brings the result of the attempt here and returns its file. What
// arrived before a break is kept for the next call.
func (l *linkedLaptop) fetchCommits(ctx context.Context, peers CommitTransport) (path string, more bool, err error) {
	dir := l.svc.evidence.path("attempts", l.att.ID)
	if err := privateDir(dir); err != nil {
		return "", false, err
	}
	path = filepath.Join(dir, "commits")
	var have int64
	if st, err := os.Stat(path); err == nil && l.tag != "" {
		have = st.Size()
	}
	body, from, tag, err := peers.ReceiveCommits(ctx, l.att.DeviceID, l.att.ID, have, l.tag)
	if err != nil {
		l.tag = "" // The next call starts again, also when the file there is new.
		return "", false, err
	}
	defer func() { _ = body.Close() }()
	if from != have {
		from = 0
	}
	l.tag = tag
	n, err := appendPart(path, from, body, l.svc.maxBundle)
	return path, n > have, err
}
