package cache

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPurgeLegacyContentKeysPreservesAdmissionKeys(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var mu sync.Mutex
	store := map[string]string{
		v2AdmissionBindingKey:            "instance-1",
		"yreader:fetch:domain:v1:abc":    "1",
		"yreader:cache:content:book1:0":  "chapter0",
		"yreader:cache:content:book1:1":  "chapter1",
		"yreader:cache:content:book2:99": "chapter99",
	}
	scanCalls := 0
	var unlinked []string

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					args, err := readTestRESPArray(br)
					if err != nil || len(args) == 0 {
						return
					}
					cmd := strings.ToUpper(args[0])
					mu.Lock()
					switch cmd {
					case "SCAN":
						scanCalls++
						// Deliberately include a non-content key in page 1 to verify client-side prefix guard!
						if args[1] == "0" {
							_, _ = c.Write([]byte(respScanReply("1", []string{
								"yreader:cache:content:book1:0",
								v2AdmissionBindingKey,
								"yreader:fetch:domain:v1:abc",
							})))
						} else {
							_, _ = c.Write([]byte(respScanReply("0", []string{
								"yreader:cache:content:book1:1",
								"yreader:cache:content:book2:99",
							})))
						}
					case "UNLINK":
						n := 0
						for _, k := range args[1:] {
							unlinked = append(unlinked, k)
							if _, ok := store[k]; ok {
								delete(store, k)
								n++
							}
						}
						_, _ = fmt.Fprintf(c, ":%d\r\n", n)
					default:
						_, _ = c.Write([]byte("-ERR unknown command\r\n"))
					}
					mu.Unlock()
				}
			}(conn)
		}
	}()

	r := NewRedis(ln.Addr().String(), time.Second)
	deleted, err := r.PurgeLegacyContentKeys(context.Background())
	if err != nil {
		t.Fatalf("PurgeLegacyContentKeys err=%v", err)
	}
	if deleted != 3 {
		t.Fatalf("deleted=%d want 3 (unlinked=%v)", deleted, unlinked)
	}
	mu.Lock()
	defer mu.Unlock()
	if store[v2AdmissionBindingKey] != "instance-1" || store["yreader:fetch:domain:v1:abc"] != "1" {
		t.Fatalf("admission keys were unexpectedly modified: %+v", store)
	}
	if len(store) != 2 {
		t.Fatalf("legacy content keys remained: %+v", store)
	}
}

func TestRedisSameEndpoint(t *testing.T) {
	a, err := ConfiguredRedis("redis://:pass@172.30.88.11:6379/0", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ConfiguredRedis("redis://:pass@172.30.88.11:6379/1", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c, err := ConfiguredRedis("redis://:pass@172.30.88.12:6379/0", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !a.SameEndpoint(b) {
		t.Fatal("same host:port different DB must report SameEndpoint=true")
	}
	if a.SameEndpoint(c) {
		t.Fatal("different host must report SameEndpoint=false")
	}
}

func readTestRESPArray(br *bufio.Reader) ([]string, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("bad array %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		sz, err := strconv.Atoi(strings.TrimPrefix(hdr, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := readFull(br, buf); err != nil {
			return nil, err
		}
		out = append(out, string(buf[:sz]))
	}
	return out, nil
}

func respScanReply(cursor string, keys []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*2\r\n$%d\r\n%s\r\n*%d\r\n", len(cursor), cursor, len(keys))
	for _, k := range keys {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(k), k)
	}
	return b.String()
}
