package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

type wave35Body struct {
	read func([]byte) (int, error)
}

func (b wave35Body) Read(p []byte) (int, error) { return b.read(p) }
func (wave35Body) Close() error                 { return nil }

type wave35Importer func(context.Context, *os.File, int64, string, string) (*service.ImportBookResult, error)

func (f wave35Importer) ImportBook(ctx context.Context, _ uuid.UUID, file *os.File, size int64, hash, _, kind string, _, _ *string) (*service.ImportBookResult, error) {
	return f(ctx, file, size, hash, kind)
}

func wave35Run(t *testing.T, ctx context.Context, tmp, name string, body io.ReadCloser, length int64, budget time.Duration, importer LocalImporter) (*httptest.ResponseRecorder, string) {
	t.Helper()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/books/import", body)
	r.ContentLength = length
	cause := &errorCauseHolder{}
	r = r.WithContext(context.WithValue(ctx, ctxErrorCause, cause))
	w := httptest.NewRecorder()
	NewServer(Deps{Import: importer, ImportTimeout: budget}).ImportLocalBook(w, r, ImportLocalBookParams{Filename: name})
	return w, cause.cause
}

func wave35Assert(t *testing.T, w *httptest.ResponseRecorder, cause string, status int, code, wantCause, retry string) {
	t.Helper()
	got := ""
	if status >= 400 {
		var response ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		got = string(response.Error.Code)
	}
	if w.Code != status || got != code || cause != wantCause || w.Header().Get("Retry-After") != retry || strings.Contains(w.Body.String(), "synthetic-private-detail") {
		t.Errorf("HTTP=%d code=%q cause=%q Retry-After=%q body=%s", w.Code, got, cause, w.Header().Get("Retry-After"), w.Body.String())
	}
}

func wave35NoTemp(t *testing.T, root string) {
	t.Helper()
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Errorf("temporary upload residue=%d err=%v", len(files), err)
	}
}

func TestWave35DeclaredAdmission(t *testing.T) {
	reads, imports := 0, 0
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent")
	body := wave35Body{read: func([]byte) (int, error) {
		reads++
		return 0, io.EOF
	}}
	w, cause := wave35Run(t, t.Context(), missing, "test.txt", body, maxLocalImportBytes+1, time.Minute,
		importFunc(func(context.Context) (*service.ImportBookResult, error) {
			imports++
			return nil, errors.New("unexpected import")
		}))
	wave35Assert(t, w, cause, 413, "payload_too_large", "", "")
	if reads != 0 || imports != 0 {
		t.Errorf("reads=%d imports=%d", reads, imports)
	}
	wave35NoTemp(t, dir)
	t.Logf("declared_bytes=%d reads=%d imports=%d absent_tmpdir=true", maxLocalImportBytes+1, reads, imports)
}

func TestWave35UploadAndCancellation(t *testing.T) {
	for _, stage := range []string{"before_read", "during_body", "between_reads", "before_import", "request_deadline", "during_import", "ordinary_body_io", "truncated_body", "ordinary_pg_after_cancel", "child_deadline", "commit_unknown", "success_after_cancel", "normal_txt", "normal_epub"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if stage == "request_deadline" {
				expired, stop := context.WithDeadline(ctx, time.Unix(0, 0))
				defer stop()
				ctx = expired
			}
			root := t.TempDir()
			var upload *os.File
			reads, imports := 0, 0
			name, kind, payload := "synth.txt", "txt", "synthetic chapter\n"
			length := int64(-1)
			if stage == "normal_epub" {
				name, kind, payload = "synth.epub", "epub", "PK\x03\x04synthetic type probe"
				length = int64(len(payload))
			}
			if stage == "before_read" {
				cancel()
			}
			body := wave35Body{read: func(p []byte) (int, error) {
				reads++
				if reads == 1 {
					if stage == "before_import" {
						cancel()
						return copy(p, payload), io.EOF
					}
					if stage == "between_reads" {
						cancel()
					}
					return copy(p, payload), nil
				}
				switch stage {
				case "during_body":
					cancel()
					if ctx.Err() != nil {
						return 0, fmt.Errorf("body read: %w", ctx.Err())
					}
				case "ordinary_body_io":
					return 0, &os.PathError{Op: "read", Path: "synthetic-private-detail", Err: io.ErrClosedPipe}
				case "truncated_body":
					return 0, io.ErrUnexpectedEOF
				}
				return 0, io.EOF
			}}
			w, cause := wave35Run(t, ctx, root, name, body, length, time.Minute, wave35Importer(
				func(importCtx context.Context, f *os.File, size int64, hash, actualKind string) (*service.ImportBookResult, error) {
					imports++
					upload = f
					if got, err := io.ReadAll(f); err != nil || string(got) != payload || size != int64(len(payload)) || actualKind != kind {
						t.Errorf("Importer read size=%d kind=%s err=%v", size, actualKind, err)
					}
					sum := sha256.Sum256([]byte(payload))
					if hash != hex.EncodeToString(sum[:]) {
						t.Error("wrong upload hash")
					}
					switch stage {
					case "during_import", "ordinary_pg_after_cancel", "commit_unknown", "success_after_cancel":
						cancel()
						if !errors.Is(importCtx.Err(), context.Canceled) {
							t.Errorf("Importer context did not observe request cancellation: %v", importCtx.Err())
						}
						switch stage {
						case "during_import":
							return nil, fmt.Errorf("import read: %w", importCtx.Err())
						case "ordinary_pg_after_cancel":
							return nil, &pgconn.PgError{Code: "XX000", Message: "synthetic-private-detail"}
						case "commit_unknown":
							return nil, fmt.Errorf("%w: %w", service.ErrCommitFailed, importCtx.Err())
						}
					case "child_deadline":
						return nil, fmt.Errorf("lookup: %w", context.DeadlineExceeded)
					}
					return &service.ImportBookResult{Created: true, Book: &repository.Book{ID: uuid.New()}}, nil
				}))
			switch stage {
			case "before_read", "during_body", "between_reads", "before_import", "during_import":
				wave35Assert(t, w, cause, 500, "internal_error", "request_canceled", "")
			case "request_deadline":
				wave35Assert(t, w, cause, 500, "internal_error", "request_deadline_exceeded", "")
			case "ordinary_body_io":
				wave35Assert(t, w, cause, 500, "internal_error", "filesystem_error", "")
			case "truncated_body":
				wave35Assert(t, w, cause, 500, "internal_error", "*errors.errorString", "")
			case "ordinary_pg_after_cancel":
				wave35Assert(t, w, cause, 500, "internal_error", "postgres_error", "")
			case "child_deadline":
				wave35Assert(t, w, cause, 504, "import_timeout", "", "10")
			case "commit_unknown":
				wave35Assert(t, w, cause, 500, "internal_error", "*fmt.wrapErrors", "")
			default:
				wave35Assert(t, w, cause, 201, "", "", "")
			}
			switch stage {
			case "before_read", "request_deadline":
				if reads != 0 {
					t.Errorf("read count=%d", reads)
				}
				fallthrough
			case "during_body", "between_reads", "before_import", "ordinary_body_io", "truncated_body":
				if imports != 0 {
					t.Errorf("Importer called %d times", imports)
				}
			default:
				if imports != 1 {
					t.Errorf("Importer called %d times", imports)
				}
			}
			if stage == "between_reads" && reads != 1 {
				t.Errorf("read again after observing cancellation: reads=%d", reads)
			}
			if upload != nil {
				if _, err := upload.Stat(); !errors.Is(err, os.ErrClosed) {
					t.Errorf("upload handle remains open: %v", err)
				}
			}
			wave35NoTemp(t, root)
			t.Logf("reads=%d imports=%d cause=%q HTTP-recorder=%d upload_temp_empty=true", reads, imports, cause, w.Code)
		})
	}
}

func TestWave35StreamingCap(t *testing.T) {
	root := t.TempDir()
	var produced int64
	const total = maxLocalImportBytes + 1
	body := wave35Body{read: func(p []byte) (int, error) {
		n := int(min(int64(len(p)), total-produced))
		if n == 0 {
			return 0, io.EOF
		}
		for i := range p[:n] {
			p[i] = 'a'
		}
		produced += int64(n)
		return n, nil
	}}
	imports := 0
	w, cause := wave35Run(t, t.Context(), root, "synth.txt", body, 1, time.Minute,
		importFunc(func(context.Context) (*service.ImportBookResult, error) {
			imports++
			return nil, errors.New("unexpected import")
		}))
	wave35Assert(t, w, cause, 413, "payload_too_large", "", "")
	if produced != total || imports != 0 {
		t.Errorf("generated=%d imports=%d", produced, imports)
	}
	wave35NoTemp(t, root)
	t.Logf("understated_Content-Length=1 generated=%d imports=%d", produced, imports)
}

type wave35TraceKey struct{}

type wave35BookInsertTrace struct {
	afterInsert func()
}

func (tr wave35BookInsertTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if strings.Contains(query.SQL, "INSERT INTO books (") {
		return context.WithValue(ctx, wave35TraceKey{}, true)
	}
	return ctx
}

func (tr wave35BookInsertTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryEndData) {
	if ctx.Value(wave35TraceKey{}) == true && query.Err == nil {
		tr.afterInsert()
	}
}

type wave35ObserveImport struct {
	inner LocalImporter
	done  func(*service.ImportBookResult, error)
}

func (o wave35ObserveImport) ImportBook(ctx context.Context, user uuid.UUID, file *os.File, size int64, hash, name, kind string, title, author *string) (*service.ImportBookResult, error) {
	result, err := o.inner.ImportBook(ctx, user, file, size, hash, name, kind, title, author)
	o.done(result, err)
	return result, err
}

func TestWave35CancellationPersistencePG(t *testing.T) {
	db := testutil.TestPool(t)
	var dbIdentity string
	if err := db.QueryRow(t.Context(), "SELECT current_database()||'/'||current_user||'/'||rolsuper::text FROM pg_roles WHERE rolname=current_user").Scan(&dbIdentity); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"after_book_insert", "after_commit"} {
		t.Run(stage, func(t *testing.T) {
			temp, root := t.TempDir(), t.TempDir()
			store, err := storage.NewLocalFS(root)
			if err != nil {
				t.Fatal(err)
			}
			var user uuid.UUID
			err = db.QueryRow(t.Context(), "INSERT INTO users (username,password_hash) VALUES ($1,'test') RETURNING id", "w35_"+uuid.NewString()).Scan(&user)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), ctxUserID, user))
			defer cancel()
			var book uuid.UUID
			var filesAtInsert int
			var traceErr error
			target := db
			if stage == "after_book_insert" {
				cfg := db.Config()
				cfg.ConnConfig.Tracer = wave35BookInsertTrace{afterInsert: func() {
					traceErr = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
						if err != nil || d.IsDir() {
							return err
						}
						filesAtInsert++
						id, err := uuid.Parse(filepath.Base(filepath.Dir(path)))
						if err != nil {
							return err
						}
						if filepath.Base(path) != "0.txt" || (book != uuid.Nil && book != id) {
							return fmt.Errorf("unexpected path %q", path)
						}
						book = id
						return nil
					})
					cancel()
				}}
				target, err = pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer target.Close()
			}
			var serviceErr error
			observed := wave35ObserveImport{inner: service.NewImportService(target, store, nil),
				done: func(result *service.ImportBookResult, err error) {
					serviceErr = err
					if stage == "after_commit" && result != nil && result.Created {
						book = result.Book.ID
						cancel()
					}
				}}
			const body = "SYNTHETIC CHAPTER BODY"
			payload := body
			w, cause := wave35Run(t, ctx, temp, "synth.txt", io.NopCloser(strings.NewReader(payload)), int64(len(payload)), 10*time.Second, observed)
			wave35NoTemp(t, temp)
			if book == uuid.Nil || ctx.Err() != context.Canceled || traceErr != nil {
				t.Fatalf("missing observed cancellation checkpoint: book=%s context=%v trace=%v", book, ctx.Err(), traceErr)
			}
			var books, chapters, mappings int
			q := "SELECT (SELECT count(*) FROM books WHERE id=$1 AND user_id=$2), (SELECT count(*) FROM chapters WHERE book_id=$1), (SELECT count(*) FROM book_source_mappings WHERE book_id=$1)"
			if err := db.QueryRow(t.Context(), q, book, user).Scan(&books, &chapters, &mappings); err != nil {
				t.Fatal(err)
			}
			key := filepath.Join(root, "local", book.String(), "0.txt")
			if stage == "after_book_insert" {
				if filesAtInsert != 1 || !errors.Is(serviceErr, context.Canceled) || errors.Is(serviceErr, service.ErrCommitFailed) || books != 0 || chapters != 0 || mappings != 0 {
					t.Errorf("pre-commit failure: files before=%d err=%v books=%d chapters=%d mappings=%d", filesAtInsert, serviceErr, books, chapters, mappings)
				}
				if _, err := os.Stat(filepath.Dir(key)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("candidate storage remains: %v", err)
				}
			} else {
				wave35Assert(t, w, cause, 201, "", "", "")
				raw, fileErr := os.ReadFile(key)
				var chapterIndex, sortOrder int
				rowErr := db.QueryRow(t.Context(), "SELECT chapter_index,sort_order FROM chapters WHERE book_id=$1", book).Scan(&chapterIndex, &sortOrder)
				if serviceErr != nil || books != 1 || chapters != 1 || mappings != 1 || fileErr != nil || string(raw) != body || rowErr != nil || chapterIndex != 0 || sortOrder != 0 {
					t.Errorf("committed readback: service=%v counts=%d/%d/%d file=%q err=%v index=%d order=%d rowErr=%v", serviceErr, books, chapters, mappings, raw, fileErr, chapterIndex, sortOrder, rowErr)
				}
				t.Logf("chapter_key=local/%s/0.txt order=%d index=%d body_sha256=%x", book, sortOrder, chapterIndex, sha256.Sum256(raw))
			}
			t.Logf("db=%s stage=%s user=%s book=%s books=%d chapters=%d mappings=%d files_at_insert=%d recorder=%d cause=%s", dbIdentity, stage, user, book, books, chapters, mappings, filesAtInsert, w.Code, cause)
		})
	}
}

func TestWave35SmallEPUBPG(t *testing.T) {
	db := testutil.TestPool(t)
	var user uuid.UUID
	if err := db.QueryRow(t.Context(), "INSERT INTO users (username,password_hash) VALUES ($1,'test') RETURNING id", "w35_"+uuid.NewString()).Scan(&user); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, file := range []struct{ name, body string }{
		{"META-INF/container.xml", "<container><rootfiles><rootfile full-path=\"content.opf\"/></rootfiles></container>"},
		{"content.opf", "<package><metadata><title>Small EPUB</title></metadata><manifest><item id=\"one\" href=\"chapter.xhtml\" media-type=\"application/xhtml+xml\"/></manifest><spine><itemref idref=\"one\"/></spine></package>"},
		{"chapter.xhtml", "<html><body><p>EPUB content.</p></body></html>"},
	} {
		part, err := archive.Create(file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(part, file.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	root, temp := t.TempDir(), t.TempDir()
	store, err := storage.NewLocalFS(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), ctxUserID, user)
	w, cause := wave35Run(t, ctx, temp, "small.epub", io.NopCloser(&data), int64(data.Len()), 10*time.Second, service.NewImportService(db, store, nil))
	wave35Assert(t, w, cause, 201, "", "", "")
	wave35NoTemp(t, temp)
	var book uuid.UUID
	var title string
	var chapterIndex int
	err = db.QueryRow(t.Context(), "SELECT b.id,b.name,c.chapter_index FROM books b JOIN chapters c ON c.book_id=b.id WHERE b.user_id=$1", user).Scan(&book, &title, &chapterIndex)
	if err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("local/%s/0.txt", book)
	stored, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(key)))
	if err != nil || title != "Small EPUB" || chapterIndex != 0 || string(stored) != "EPUB content." {
		t.Errorf("EPUB readback %s: title=%q index=%d body=%q err=%v", key, title, chapterIndex, stored, err)
	}
	t.Logf("epub_key=%s title=%q chapter_index=%d body_sha256=%x", key, title, chapterIndex, sha256.Sum256(stored))
}
