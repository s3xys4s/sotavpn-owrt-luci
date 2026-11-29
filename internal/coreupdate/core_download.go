package coreupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

// Use separate, bounded requests. Some networks stall a large CDN response
// after its first TLS records. Resume only against the same representation.
const downloadChunk = 512 << 10

type coreTransfer struct {
	url           string
	offset, total int64
	limit         int64
	requestSize   int64
	validator     string
}

func (d *coreTransfer) readChunk(ctx context.Context, out io.Writer) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return false, err
	}
	size := d.requestSize
	if size == 0 {
		size = downloadChunk
	}
	end := d.offset + size - 1
	if d.limit > 0 {
		end = min(end, d.limit-1)
	}
	if d.total > 0 && end >= d.total {
		end = d.total - 1
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", d.offset, end))
	if d.validator != "" {
		req.Header.Set("If-Range", d.validator)
	}
	resp, err := requestClient(ctx).Do(req)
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
	if err != nil && d.offset > 0 && d.offset < total && validator == "" {
		return false, errSiteMetadata
	}
	return true, err
}

// fill retries only the missing suffix of this range. Other workers never write here.
func (d *coreTransfer) fill(ctx context.Context, out io.Writer) error {
	failures := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := d.offset
		part, cancel := context.WithTimeout(ctx, 8*time.Second)
		retry, err := d.readChunk(part, out)
		cancel()
		if err != nil {
			var ferr *os.PathError
			if !retry || errors.As(err, &ferr) {
				return err
			}
			if d.offset == start {
				failures++
			} else {
				failures = 0
				// Some paths consistently stall after the first TLS record.
				// Finish this worker’s ranges inside the observed transfer window.
				if received := d.offset - start; received <= 32<<10 {
					d.requestSize = 16 << 10
				}
			}
			if failures >= 3 {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if d.total > 0 && d.offset >= min(d.limit, d.total) {
			return nil
		}
	}
}

// The first response fixes the length and validator before workers request
// disjoint ranges. A server returning the whole object completes in one request.
func (src source) transfer(ctx context.Context, f *os.File) error {
	first := coreTransfer{url: src.url, limit: 16 << 10}
	if err := first.fill(ctx, f); err != nil {
		return err
	}
	if first.offset == first.total {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var tasks sync.WaitGroup
	jobs := make(chan int64)
	firstError := make(chan error, 1)
	for i := 0; i < 8; i++ {
		tasks.Add(1)
		go func() {
			defer tasks.Done()
			var requestSize int64
			for offset := range jobs {
				part := coreTransfer{url: src.url, requestSize: requestSize, offset: offset, total: first.total, limit: min(offset+downloadChunk, first.total), validator: first.validator}
				if err := part.fill(ctx, io.NewOffsetWriter(f, offset)); err != nil {
					select {
					case firstError <- err:
					default:
					}
					cancel()
					return
				}
				requestSize = part.requestSize
			}
		}()
	}
send:
	for offset := first.offset; offset < first.total; offset += downloadChunk {
		select {
		case <-ctx.Done():
			break send
		case jobs <- offset:
		}
	}
	close(jobs)
	tasks.Wait()
	select {
	case err := <-firstError:
		return err
	default:
		return ctx.Err()
	}
}

func (src source) downloadCorePackage(ctx context.Context, path string, c Release) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := src.transfer(ctx, f); err != nil {
		return err
	}
	if c.PackageHash != "" {
		actual, err := HashFile(path)
		if err != nil {
			return err
		}
		if actual != c.PackageHash {
			return errors.New("Версия на сайте Sota отличается от проверенной сборки")
		}
	}
	return nil
}
