package uc

import (
	"context"
	"io"
)

type fakeMirrorBackup struct {
	content                  string
	result                   error
	cancelledSeen            bool
	returnsTheContextOnAbort bool
}

func (f *fakeMirrorBackup) Do(ctx context.Context, _ string, archive io.Writer) error {
	if _, err := io.WriteString(archive, f.content); err != nil {
		<-ctx.Done()
		f.cancelledSeen = true
		if f.returnsTheContextOnAbort {
			return ctx.Err()
		}
		return err
	}
	return f.result
}

type fakeBlobRepository struct {
	upload func(blobName string, in io.Reader) (string, error)
}

func (f fakeBlobRepository) Upload(_ context.Context, blobName string, in io.Reader) (string, error) {
	return f.upload(blobName, in)
}
