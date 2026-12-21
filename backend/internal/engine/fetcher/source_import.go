package fetcher

import (
	"context"
	"errors"
	"net/http"
)

// SourceImportMaxBodyBytes bounds decoded responses for remote source import.
const SourceImportMaxBodyBytes = 32 << 20

// ErrSourceImportTooLarge distinguishes the import contract from ordinary
// upstream body limits (including the unchanged v1 generic mapping).
var ErrSourceImportTooLarge = errors.New("remote source import exceeds its payload budget")

type SourceImportFetcher struct{ fetcher Fetcher }

// ForSourceImport reuses the existing transport, redirect checks, domain
// admission, timeouts and retry policy. Only bounded text decode changes.
func (f *Fetcher) ForSourceImport() *SourceImportFetcher {
	copy := *f
	copy.cfg.MaxBodyBytes = SourceImportMaxBodyBytes
	return &SourceImportFetcher{fetcher: copy}
}

func (f *SourceImportFetcher) Get(ctx context.Context, target string, headers http.Header) (*Response, error) {
	response, err := f.fetcher.Get(ctx, target, headers)
	if errors.Is(err, ErrBodyTooLarge) {
		return nil, errors.Join(ErrSourceImportTooLarge, err)
	}
	return response, err
}
