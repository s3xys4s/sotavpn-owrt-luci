package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// Use separate, bounded requests. Some networks stall a large CDN response
// after its first TLS records. Resume only against the same representation.
const downloadChunk = 2 << 20

type coreTransfer struct {
	offset, total int64
	validator     string
}

func (d *coreTransfer) readChunk(ctx context.Context, out io.Writer) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, coreCDN, nil)
	if err != nil {
		return false, err
	}
	end := d.offset + downloadChunk - 1
	if d.total > 0 && end >= d.total {
		end = d.total - 1
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", d.offset, end))
	if d.validator != "" {
		req.Header.Set("If-Range", d.validator)
	}
	resp, err := updateClient.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	validator := resp.Header.Get("ETag")
	if validator == "" {
		validator = resp.Header.Get("Last-Modified")
	}
	if d.offset > 0 && d.validator != validator {
		return false, errSiteMetadata
	}
	var length, total int64
	switch resp.StatusCode {
	case http.StatusPartialContent:
		var first, last int64
		cr := resp.Header.Get("Content-Range")
		n, _ := fmt.Sscanf(cr, "bytes %d-%d/%d", &first, &last, &total)
		if n != 3 || cr != fmt.Sprintf("bytes %d-%d/%d", first, last, total) || first != d.offset || last < first || last != min(end, total-1) {
			return false, errSiteMetadata
		}
		length = last - first + 1
	case http.StatusOK:
		if d.offset != 0 {
			return false, errSiteMetadata
		}
		total = resp.ContentLength
		length = total
	default:
		return resp.StatusCode >= 500, fmt.Errorf("Sota CDN HTTP %d", resp.StatusCode)
	}
	if total <= 0 || total > maxDeb || d.total != 0 && total != d.total || resp.ContentLength >= 0 && length != resp.ContentLength {
		return false, errSiteMetadata
	}
	if length < total && validator == "" {
		return false, errSiteMetadata
	}
	d.total, d.validator = total, validator
	n, err := io.CopyN(out, resp.Body, length)
	d.offset += n
	return true, err
}

func downloadCorePackage(ctx context.Context, path string, c coreRelease) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	var transfer coreTransfer
	failures := 0
	for transfer.total == 0 || transfer.offset < transfer.total {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := transfer.offset
		chunk, cancel := context.WithTimeout(ctx, 25*time.Second)
		retry, err := transfer.readChunk(chunk, f)
		cancel()
		if err != nil {
			var fileErr *os.PathError
			if !retry || errors.As(err, &fileErr) {
				return err
			}
			if transfer.offset == start {
				failures++
			} else {
				failures = 0
			}
			if failures >= 3 {
				return errors.New("Не удалось скачать пакет с сайта Sota")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		} else {
			failures = 0
		}
	}
	if c.PackageHash != "" {
		actual, err := hashFile(path)
		if err != nil {
			return err
		}
		if actual != c.PackageHash {
			return errors.New("Версия на сайте Sota отличается от проверенной сборки")
		}
	}
	return nil
}
