package vm

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// mediaProbeTimeout bounds the check of a streamed media URL.
const mediaProbeTimeout = 15 * time.Second

// mediaProbeClient fetches the way QEMU's curl block driver does for CD-ROM
// media: through the environment's proxy settings and without verifying
// TLS certificates, matching a BMC's virtual media with VerifyCertificate
// off.
var mediaProbeClient = &http.Client{
	Timeout: mediaProbeTimeout,
	Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // virtual media does not verify certificates
	},
}

// probeMediaURL checks that a URL serves an image QEMU can stream: QEMU
// reads CD-ROM media on demand with HTTP range requests, so a server that
// answers a range request with the whole file cannot be used.
func probeMediaURL(ctx context.Context, rawURL string) error {
	ctx, cancel := context.WithTimeout(ctx, mediaProbeTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Range", "bytes=0-0")
	response, err := mediaProbeClient.Do(request)
	if err != nil {
		// The caller already names the URL; keep only the cause.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("fetch the image: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	switch response.StatusCode {
	case http.StatusPartialContent:
		return nil
	case http.StatusOK:
		return errors.New("the server does not support HTTP range requests, which streamed media needs")
	default:
		return fmt.Errorf("the server answered %s", response.Status)
	}
}
