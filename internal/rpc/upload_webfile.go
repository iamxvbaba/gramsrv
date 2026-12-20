package rpc

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/iamxvbaba/td/tg"

	"github.com/iamxvbaba/td/tlprofile"
	"telesrv/internal/domain"
	"telesrv/internal/safehttp"
)

// validFiniteCoord validates that a coordinate is finite and within [-bound, bound]
// (NaN/±Inf are always rejected).
func validFiniteCoord(v, bound float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= -bound && v <= bound
}

// This file implements upload.getWebFile. The only real path currently is the map
// thumbnail of a geo/venue message (inputWebFileGeoPointLocation): both TDesktop and
// DrKLO Android call it when rendering a location message. The map image is provided by
// the files service: with a Mapbox proxy configured it is a real static map (an
// on-disk cache keeps parts consistent), otherwise a deterministic placeholder
// synthesis (see app/files/maptile.go and maptile_proxy.go); access_hash is not
// validated (it is generated randomly at send time and not persisted, and a map
// thumbnail has no confidentiality). The URL form (inputWebFileLocation) only proxies a
// web document already registered in the inline registry; a client-fabricated
// URL/access_hash is still explicitly rejected, so the server does not become an open
// proxy.

// maxWebFileChunkLimit matches upload.getFile's single-request limit, preventing an
// oversized client limit from amplifying memory.
const (
	maxWebFileChunkLimit      = maxUploadGetFileChunkLimit
	inlineWebFileFetchTimeout = 10 * time.Second
)

type inlineWebFileFetcher func(ctx context.Context, document domain.BotInlineWebDocument) ([]byte, string, error)

var fetchInlineWebFile inlineWebFileFetcher = defaultFetchInlineWebFile

func (r *Router) registerUploadWebFile(d *tlprofile.Dispatcher) {
	registerRPC[*tg.UploadGetWebFileRequest](d, tlprofile.SemanticMethodUploadGetWebFile, func(ctx context.Context, layerRequest *tg.UploadGetWebFileRequest) (any, error) {
		return r.onUploadGetWebFile(ctx, layerRequest)
	})
}

func (r *Router) onUploadGetWebFile(ctx context.Context, req *tg.UploadGetWebFileRequest) (*tg.UploadWebFile, error) {
	if r.deps.Files == nil {
		return nil, notImplementedErr()
	}
	userID, ok, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if !ok || userID == 0 {
		return nil, locationInvalidErr()
	}
	if req.Offset < 0 || req.Limit <= 0 || req.Limit > maxWebFileChunkLimit {
		return nil, limitInvalidErr()
	}
	if loc, ok := req.Location.(*tg.InputWebFileLocation); ok {
		return r.onUploadGetRegisteredWebFile(ctx, loc, req.Offset, req.Limit)
	}
	loc, ok := req.Location.(*tg.InputWebFileGeoPointLocation)
	if !ok {
		return nil, locationInvalidErr()
	}
	point, ok := loc.GeoPoint.(*tg.InputGeoPoint)
	// NaN compares false against everything and would slip through the range check, so
	// it must be explicitly rejected (NaN/Inf would pollute the cache key and upstream
	// URL).
	if !ok || !validFiniteCoord(point.Lat, 90) || !validFiniteCoord(point.Long, 180) {
		return nil, locationInvalidErr()
	}
	full, mime := r.deps.Files.GeoMapTile(point.Lat, point.Long, loc.W, loc.H, loc.Zoom, loc.Scale)
	if len(full) == 0 {
		return nil, locationInvalidErr()
	}
	fileType := webFileStorageType(mime)
	if req.Offset >= len(full) {
		return &tg.UploadWebFile{
			Size:     len(full),
			MimeType: mime,
			FileType: fileType,
			Mtime:    int(r.clock.Now().Unix()),
			Bytes:    []byte{},
		}, nil
	}
	end := req.Offset + req.Limit
	if end > len(full) {
		end = len(full)
	}
	return &tg.UploadWebFile{
		Size:     len(full),
		MimeType: mime,
		FileType: fileType,
		Mtime:    int(r.clock.Now().Unix()),
		Bytes:    full[req.Offset:end],
	}, nil
}

func (r *Router) onUploadGetRegisteredWebFile(ctx context.Context, loc *tg.InputWebFileLocation, offset, limit int) (*tg.UploadWebFile, error) {
	if loc.URL == "" || loc.AccessHash == 0 {
		return nil, locationInvalidErr()
	}
	_, data, mime, err := r.registeredInlineWebDocumentBytes(ctx, loc.URL, loc.AccessHash)
	if err != nil {
		return nil, locationInvalidErr()
	}
	fileType := storageFileType(mime, data)
	if offset >= len(data) {
		return &tg.UploadWebFile{
			Size:     len(data),
			MimeType: mime,
			FileType: fileType,
			Mtime:    int(r.clock.Now().Unix()),
			Bytes:    []byte{},
		}, nil
	}
	end := offset + limit
	if end > len(data) {
		end = len(data)
	}
	return &tg.UploadWebFile{
		Size:     len(data),
		MimeType: mime,
		FileType: fileType,
		Mtime:    int(r.clock.Now().Unix()),
		Bytes:    append([]byte(nil), data[offset:end]...),
	}, nil
}

func (r *Router) registeredInlineWebDocumentBytes(ctx context.Context, url string, accessHash int64) (domain.BotInlineWebDocument, []byte, string, error) {
	document, data, mime, ok := r.inlines.webDocumentForDownloadContext(ctx, r.clock.Now(), url, accessHash)
	if !ok {
		return domain.BotInlineWebDocument{}, nil, "", locationInvalidErr()
	}
	if len(data) == 0 {
		fetched, fetchedMime, err := fetchInlineWebFile(ctx, document)
		if err != nil {
			return domain.BotInlineWebDocument{}, nil, "", err
		}
		if len(fetched) == 0 || len(fetched) > domain.MaxBotInlineWebSize {
			return domain.BotInlineWebDocument{}, nil, "", locationInvalidErr()
		}
		data = fetched
		mime = normalizeInlineWebFileMime(fetchedMime, data, document.MimeType)
		r.inlines.cacheWebDocumentBytesContext(ctx, r.clock.Now(), document.URL, document.AccessHash, data, mime)
	}
	if mime == "" {
		mime = document.MimeType
	}
	return document, data, mime, nil
}

func webFileStorageType(mime string) tg.StorageFileTypeClass {
	switch mime {
	case "image/jpeg":
		return &tg.StorageFileJpeg{}
	case "image/webp":
		return &tg.StorageFileWebp{}
	default:
		return &tg.StorageFilePng{}
	}
}

func defaultFetchInlineWebFile(ctx context.Context, document domain.BotInlineWebDocument) ([]byte, string, error) {
	if err := validateInlineWebURL(document.URL, true); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, inlineWebFileFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, document.URL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "telesrv-inline-webfile")
	client := &http.Client{
		Timeout: inlineWebFileFetchTimeout,
		Transport: &http.Transport{
			Proxy:       nil,
			DialContext: safeExternalDialContext,
		},
		CheckRedirect: inlineWebFileRedirectPolicy,
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, "", errors.New("webfile fetch status " + strconv.Itoa(resp.StatusCode))
	}
	if resp.ContentLength > int64(domain.MaxBotInlineWebSize) {
		return nil, "", webDocumentSizeTooBigErr()
	}
	limited := io.LimitReader(resp.Body, int64(domain.MaxBotInlineWebSize)+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, "", err
	}
	if len(data) > domain.MaxBotInlineWebSize {
		return nil, "", webDocumentSizeTooBigErr()
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func inlineWebFileRedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || req == nil || req.URL == nil || !strings.EqualFold(req.URL.Scheme, "https") {
		return errors.New("webfile redirect rejected")
	}
	return nil
}

func safeExternalDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return safehttp.DialContext(ctx, network, address)
}

func safeExternalIP(ip net.IP) bool {
	return safehttp.PublicIP(ip)
}

func normalizeInlineWebFileMime(header string, data []byte, fallback string) string {
	mime := strings.TrimSpace(strings.Split(header, ";")[0])
	if !validInlineWebMime(mime) {
		mime = http.DetectContentType(data)
	}
	if !validInlineWebMime(mime) {
		mime = fallback
	}
	return mime
}
