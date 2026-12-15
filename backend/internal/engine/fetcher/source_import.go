package fetcher

// SourceImportMaxBodyBytes bounds the decoded response for the dedicated
// remote source import operation. It does not change ordinary fetching.
const SourceImportMaxBodyBytes = 32 << 20

// ForSourceImport reuses the existing transport, redirect checks, domain
// admission, timeouts and retry policy. Only its bounded text decode changes.
func (f *Fetcher) ForSourceImport() *Fetcher {
	copy := *f
	copy.cfg.MaxBodyBytes = SourceImportMaxBodyBytes
	return &copy
}
