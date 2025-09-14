package traefik_body_rewrite

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// Config holds the plugin configuration.
type Config struct {
	HeaderName         string `json:"headerName"`
	ReplacementPattern string `json:"replacementPattern"`
	Replacement        string `json:"replacement"`
	Debug              bool   `json:"debug"`
}

// Default config
func CreateConfig() *Config {
	return &Config{
		HeaderName:         "Origin",
		ReplacementPattern: `https://origin(/.*)`,
		Replacement:        "{header}$1",
		Debug:              false,
	}
}

type BodyRewrite struct {
	next              http.Handler
	name              string
	headerName        string
	replacementRegexp *regexp.Regexp
	replacement       string
	debug             bool
}

func New(_ context.Context, next http.Handler, config *Config, name string) (http.Handler, error) {
	re, err := regexp.Compile(config.ReplacementPattern)
	if err != nil {
		return nil, err
	}

	return &BodyRewrite{
		next:              next,
		name:              name,
		headerName:        config.HeaderName,
		replacementRegexp: re,
		replacement:       config.Replacement,
		debug:             config.Debug,
	}, nil
}

func (br *BodyRewrite) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	// Capture backend response (isolated headers + body)
	rec := newBodyCapture()
	br.next.ServeHTTP(rec, req)

	// Determine status (default 200 if backend didn't call WriteHeader)
	status := rec.statusCode
	if status == 0 {
		status = http.StatusOK
	}

	// Get header value from the incoming request
	headerValue := req.Header.Get(br.headerName)
	if br.debug {
		fmt.Printf("[body-rewrite] header=%s value=%s\n", br.headerName, headerValue)
	}

	// If header missing, just forward original bytes (backend's raw body)
	if headerValue == "" {
		if br.debug {
			fmt.Printf("[body-rewrite] header missing, skipping rewrite\n")
		}
		copyHeaders(rw, rec.Header())
		rw.WriteHeader(status)
		_, _ = io.Copy(rw, rec.body)
		return
	}

	// Work on a decompressed body if backend sent gzip
	headers := rec.Header().Clone()
	isGzip := strings.EqualFold(headers.Get("Content-Encoding"), "gzip")

	var body []byte
	var err error
	if isGzip {
		if br.debug {
			fmt.Printf("[body-rewrite] decompressing gzip body\n")
		}
		body, err = gunzipData(rec.body.Bytes())
		if err != nil {
			if br.debug {
				fmt.Printf("[body-rewrite] failed to decompress gzip: %v\n", err)
			}
			copyHeaders(rw, headers)
			rw.WriteHeader(status)
			_, _ = io.Copy(rw, rec.body)
			return
		}
	} else {
		body = rec.body.Bytes()
	}

	// Prepare replacement template (inject header value)
	replacementTemplate := []byte(strings.ReplaceAll(br.replacement, "{header}", headerValue))
	if br.debug {
		fmt.Printf("[body-rewrite] replacement pattern=%s replacement=%s\n",
			br.replacementRegexp.String(), string(replacementTemplate))
	}

	// Find all submatch indices
	allMatches := br.replacementRegexp.FindAllSubmatchIndex(body, -1)
	if br.debug {
		fmt.Printf("[body-rewrite] matches found=%d\n", len(allMatches))
	}

	// If no matches — forward original (but keep original compression if any)
	if len(allMatches) == 0 {
		if br.debug {
			fmt.Printf("[body-rewrite] no matches, forwarding original body\n")
		}
		copyHeaders(rw, headers)
		rw.WriteHeader(status)
		// If backend sent gzip, write the raw (compressed) bytes
		_, _ = io.Copy(rw, rec.body)
		return
	}

	// Build the modified body by copying unmatched ranges and expanding replacement for each match
	var out bytes.Buffer
	last := 0
	for _, loc := range allMatches {
		if len(loc) < 2 {
			continue
		}
		start := loc[0]
		end := loc[1]
		// Append bytes between last and start (unmatched part)
		if start > last {
			out.Write(body[last:start])
		}
		// Expand replacement template using the match indices for this match{
		expanded := br.replacementRegexp.Expand(nil, replacementTemplate, body, loc)
		out.Write(expanded)
		last = end
	}
	// Append the tail of the body after the last match
	if last < len(body) {
		out.Write(body[last:])
	}

	modified := out.Bytes()

	// If original was gzip, recompress modified content and restore header
	if isGzip {
		if br.debug {
			fmt.Printf("[body-rewrite] recompressing gzip body\n")
		}
		modified, err = gzipData(modified)
		if err != nil {
			if br.debug {
				fmt.Printf("[body-rewrite] failed to recompress gzip: %v\n", err)
			}
			copyHeaders(rw, headers)
			rw.WriteHeader(status)
			_, _ = rw.Write(rec.body.Bytes())
			return
		}
		headers.Set("Content-Encoding", "gzip")
	} else {
		headers.Del("Content-Encoding")
	}

	// Content-Length must be removed (we're writing body of different length)
	headers.Del("Content-Length")

	// Copy headers and write modified response
	copyHeaders(rw, headers)
	rw.WriteHeader(status)
	_, _ = rw.Write(modified)

	if br.debug {
		fmt.Printf("[body-rewrite] wrote %d bytes with status %d\n", len(modified), status)
	}
}

// bodyCapture buffers response fully (headers + body + status)
type bodyCapture struct {
	header     http.Header
	body       *bytes.Buffer
	statusCode int
}

func newBodyCapture() *bodyCapture {
	return &bodyCapture{
		header:     make(http.Header),
		body:       new(bytes.Buffer),
		statusCode: 0,
	}
}

func (b *bodyCapture) Header() http.Header {
	return b.header
}

func (b *bodyCapture) WriteHeader(statusCode int) {
	b.statusCode = statusCode
}

func (b *bodyCapture) Write(p []byte) (int, error) {
	return b.body.Write(p)
}

// copyHeaders copies headers from captured response to the real one
func copyHeaders(dst http.ResponseWriter, src http.Header) {
	for k, v := range src {
		for _, vv := range v {
			dst.Header().Add(k, vv)
		}
	}
}

// gunzipData decompresses gzip data
func gunzipData(data []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// gzipData compresses data with gzip
func gzipData(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	w.Close()
	return buf.Bytes(), nil
}
