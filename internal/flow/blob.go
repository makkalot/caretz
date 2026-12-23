package flow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/makkalot/caretz/lib/eventing"
)

const inlineLimit = 16 * 1024

// SaveReport writes report.md into the current run's folder.
func SaveReport(ctx context.Context, s *Steps, data []byte) error {
	if s.run.blobs == nil {
		return fmt.Errorf("flow has no report store")
	}
	if err := s.run.blobs.Write(ctx, "report.md", data); err != nil {
		return fmt.Errorf("save flow report: %w", err)
	}
	return nil
}

// BlobStore is scoped to one run's session folder.
type BlobStore interface {
	Read(ctx context.Context, name string) ([]byte, error)
	Write(ctx context.Context, name string, data []byte) error
}

// DirectoryBlobs stores blobs in a caller-owned session root.
type DirectoryBlobs struct {
	Root *os.Root
}

func (d DirectoryBlobs) Read(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return d.Root.ReadFile(name)
}

func (d DirectoryBlobs) Write(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	temp := ".flow-" + rand.Text()
	file, err := d.Root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(err, removeBlobTemp(d.Root, temp))
	}
	if err := d.Root.Rename(temp, name); err != nil {
		return errors.Join(err, removeBlobTemp(d.Root, temp))
	}
	return nil
}

func removeBlobTemp(root *os.Root, name string) error {
	err := root.Remove(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func blobName(hash string) string { return "flow-" + hash + ".json" }

func saveValue(ctx context.Context, blobs BlobStore, data json.RawMessage) (*eventing.FlowValue, error) {
	if len(data) <= inlineLimit {
		return &eventing.FlowValue{Inline: string(data)}, nil
	}
	if blobs == nil {
		return nil, fmt.Errorf("flow has no blob store")
	}
	hash := digest(data)
	name := blobName(hash)
	if err := blobs.Write(ctx, name, data); err != nil {
		return nil, fmt.Errorf("write flow blob %s: %w", name, err)
	}
	return &eventing.FlowValue{Blob: &eventing.FlowBlob{Hash: hash, Name: name}}, nil
}

// ReadValue verifies a saved value before returning its JSON.
func ReadValue(ctx context.Context, blobs BlobStore, value *eventing.FlowValue) (json.RawMessage, error) {
	if value == nil {
		return nil, fmt.Errorf("missing flow value")
	}
	data := []byte(value.Inline)
	if blob := value.Blob; blob != nil {
		hash, err := hex.DecodeString(blob.Hash)
		if err != nil || len(hash) != sha256.Size || blob.Name != blobName(blob.Hash) {
			return nil, fmt.Errorf("invalid flow blob reference")
		}
		if blobs == nil {
			return nil, fmt.Errorf("flow has no blob store")
		}
		data, err = blobs.Read(ctx, blob.Name)
		if err != nil {
			return nil, fmt.Errorf("read flow blob %s: %w", blob.Name, err)
		}
		if digest(data) != blob.Hash {
			return nil, fmt.Errorf("flow blob %s has changed", blob.Name)
		}
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("invalid JSON in flow value")
	}
	return data, nil
}
