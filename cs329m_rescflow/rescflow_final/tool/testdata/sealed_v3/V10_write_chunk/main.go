// Adapted from tus/tusd pkg/filestore/filestore.go (fileUpload.WriteChunk).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

var mode string

type FileInfo struct {
	ID     string
	Size   int64
	Offset int64
}

type fileUpload struct {
	// info stores the current information about the upload
	info FileInfo
	// binPath is the path to the binary file (which has no extension)
	binPath string

	fileModePerm fs.FileMode
}

func (upload *fileUpload) WriteChunk(ctx context.Context, offset int64, src io.Reader) (int64, error) {
	file, err := os.OpenFile(upload.binPath, os.O_WRONLY|os.O_APPEND, upload.fileModePerm)
	fmt.Println("open bin", err == nil)
	if err != nil {
		return 0, err
	}
	// Avoid the use of defer file.Close() here to ensure no errors are lost
	// See https://github.com/tus/tusd/issues/698.

	n, err := io.Copy(file, src)
	upload.info.Offset += n
	if err != nil {
		cerr := file.Close()
		fmt.Println("close bin", cerr == nil)
		return n, err
	}

	cerr := file.Close()
	fmt.Println("close bin", cerr == nil)
	return n, cerr
}

// failingReader yields some bytes and then fails, like a dropped client connection.
type failingReader struct {
	data string
	done bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errors.New("connection reset")
	}
	r.done = true
	return copy(p, r.data), nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	upload := &fileUpload{info: FileInfo{ID: "abc", Size: 64}, binPath: path + ".bin", fileModePerm: 0o644}
	if mode != "missing" {
		_ = os.WriteFile(upload.binPath, nil, 0o644)
	}
	defer os.Remove(upload.binPath)

	chunks := []io.Reader{strings.NewReader("first-chunk;"), strings.NewReader("second-chunk;")}
	if mode == "readerr" {
		chunks[1] = &failingReader{data: "partial"}
	}
	for i, c := range chunks {
		n, err := upload.WriteChunk(context.Background(), upload.info.Offset, c)
		fmt.Println("chunk", i, "n", n, "err", err != nil, "offset", upload.info.Offset)
	}
	data, err := os.ReadFile(upload.binPath)
	fmt.Println("stored", err == nil, string(data))
	fmt.Println("returned")
}
