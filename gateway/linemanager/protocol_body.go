package linemanager

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// MapMediaPassthrough retains multipart files and fields exactly while replacing
// only the configured model. Storage retains the host's disk spill behavior.
func MapMediaPassthrough(c *gin.Context, storage common.BodyStorage) (common.BodyStorage, error) {
	if c.GetString(TargetModelKey) == "" {
		return storage, nil
	}
	mediaType, parameters, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		return MapPassthrough(c, storage)
	}
	if parameters["boundary"] == "" {
		return nil, errors.New("multipart boundary is required")
	}
	source, err := storage.NewReader()
	if err != nil {
		return nil, err
	}
	defer source.Close()
	reader, writer := io.Pipe()
	defer reader.Close()
	target := c.GetString(TargetModelKey)
	go func() {
		form := multipart.NewWriter(writer)
		copyErr := form.SetBoundary(parameters["boundary"])
		parts := multipart.NewReader(source, parameters["boundary"])
		for copyErr == nil {
			part, err := parts.NextRawPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				copyErr = err
				break
			}
			if part.FormName() != "model" {
				var output io.Writer
				output, copyErr = form.CreatePart(part.Header)
				if copyErr == nil {
					_, copyErr = io.Copy(output, part)
				}
			}
			_ = part.Close()
		}
		if copyErr == nil {
			copyErr = form.WriteField("model", target)
		}
		if copyErr == nil {
			copyErr = form.Close()
		}
		_ = writer.CloseWithError(copyErr)
	}()
	// Rewriting one field adds bounded MIME framing and at most 200 model bytes.
	return common.CreateBodyStorageFromReader(reader, storage.Size(), storage.Size()+8192)
}
