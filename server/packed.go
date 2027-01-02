package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// The long lists go out packed with gzip, to whoever says they take it: they
// are JSON with the same names over and over, and shrink to between a half and
// an eighth of their size. Mattermost packs its own answers, and passes a
// plugin's on as they are.
//
// Only an answer whose handler asks for it is packed, by ending in writeList
// or writeListRaw: GET /streams, /boards, /banners, /looks, /levels,
// /accounts, /stream-chat, /clips and /clips/cards. How small an answer gets
// says something about what is in it, so nothing that can carry a stream key,
// a token or a code may ever end in them: not /me, and not anything of an
// admin's. Nor anything that answers a range.

// packedFrom is the size from which an answer is packed. A smaller one fits in
// one packet as it is.
const packedFrom = 1400

// packers are gzip writers for the next answer: a new one is a megabyte to set
// up, which costs more than packing with it does.
var packers = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// writeList is writeJSON for one of the long lists, with a 200.
func writeList(w http.ResponseWriter, r *http.Request, list any) {
	var raw bytes.Buffer
	_ = json.NewEncoder(&raw).Encode(list)
	writeListRaw(w, r, raw.Bytes())
}

// writeListRaw is writeList for a list that is JSON already.
func writeListRaw(w http.ResponseWriter, r *http.Request, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	variesByPacking(w)

	if len(raw) >= packedFrom && takesGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		raw = packed(raw)
	}

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// packed is raw in gzip's form. In memory first, so that it goes out in one
// piece: every write is a call to Mattermost.
func packed(raw []byte) []byte {
	var out bytes.Buffer

	packer, _ := packers.Get().(*gzip.Writer)
	defer packers.Put(packer)

	packer.Reset(&out)
	_, _ = packer.Write(raw)
	_ = packer.Close()

	return out.Bytes()
}

// variesByPacking says that an answer depends on whether the reader takes
// gzip, for anything in between that keeps one. Also on an answer that was too
// short to pack, and on a 304. Beside what Mattermost has put there itself,
// and once, however many of those that write one answer ask for it.
func variesByPacking(w http.ResponseWriter) {
	if !slices.Contains(w.Header().Values("Vary"), "Accept-Encoding") {
		w.Header().Add("Vary", "Accept-Encoding")
	}
}

// takesGzip reports whether a request says, by name, that it can read gzip.
func takesGzip(r *http.Request) bool {
	for _, header := range r.Header.Values("Accept-Encoding") {
		for _, one := range strings.Split(header, ",") {
			coding, rest, _ := strings.Cut(one, ";")
			if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
				continue
			}

			// "q=0" is how a request says it can not, as in takesAVIF.
			weight := strings.ReplaceAll(strings.ToLower(rest), " ", "")

			return strings.TrimRight(weight, "0.") != "q="
		}
	}

	return false
}
