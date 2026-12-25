package cache

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBatch5YLB035RESPBoundary(t *testing.T) {
	for _, c := range []struct{ op, reply string }{
		{"Keys", "*-1\r\n"}, {"SetEX", "+QUEUED\r\n"}, {"Get", "$3\r\nabcXX"}, {"readBulk", "$3\r\nabcXX"},
	} {
		t.Run(c.op, func(t *testing.T) {
			defer func() {
				if v := recover(); v != nil {
					t.Errorf("protocol panic: %v", v)
				}
			}()
			if c.op == "readBulk" {
				v, e := readBulk(bufio.NewReader(strings.NewReader(c.reply)))
				if e == nil {
					t.Fatal("invalid bulk accepted", v)
				}
				return
			}
			commands := make(chan []string, 1)
			r := NewRedis(fakeRedis(t, []string{c.reply}, commands), time.Second)
			switch c.op {
			case "Keys":
				v, e := r.Keys(t.Context(), "synthetic:*")
				if e != nil || v != nil {
					t.Fatal(v, e)
				}
			case "SetEX":
				if e := r.SetEX(t.Context(), "synthetic", []byte("abc"), time.Minute); e == nil {
					t.Fatal("non OK accepted")
				}
			case "Get":
				v, e := r.Get(t.Context(), "synthetic")
				if e == nil {
					t.Fatal("bad terminator accepted", string(v))
				}
			}
		})
	}
}
func TestBatch5RealValkey(t *testing.T) {
	proof := os.Getenv("TEST_BATCH5_VALKEY_PROOF")
	if proof == "" {
		t.Skip("requires isolated Valkey fixture")
	}
	if len(proof) != 36 {
		t.Fatal("fixture proof invalid")
	}
	r := NewRedis("127.0.0.1:6379", 2*time.Second)
	key := "batch5:" + proof
	got, e := r.Get(t.Context(), key+":proof")
	if e != nil || string(got) != proof {
		t.Fatal("fixture identity mismatch", e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := fmt.Sprintf("%s:%d", key, i)
			if e := r.SetEX(t.Context(), k, []byte(k), time.Minute); e != nil {
				t.Error(e)
				return
			}
			v, e := r.Get(t.Context(), k)
			if e != nil || string(v) != k {
				t.Error("roundtrip", e, string(v))
			}
		}(i)
	}
	wg.Wait()
	keys, e := r.Keys(t.Context(), key+":*")
	if e != nil || len(keys) != 9 {
		t.Fatal(keys, e)
	}
	t.Log("8 concurrent SETEX/GET, KEYS exact nine owned keys")
}
