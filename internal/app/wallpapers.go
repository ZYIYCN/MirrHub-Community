package app

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxWallpaperSize = 20 << 20

func (s *Service) wallpaperPath(orientation string) (string, bool) {
	if orientation != "landscape" && orientation != "portrait" {
		return "", false
	}
	return filepath.Join(filepath.Dir(s.cfg.SettingsPath), "wallpapers", orientation+".img"), true
}

func (s *Service) getWallpapers(w http.ResponseWriter, _ *http.Request) {
	response := map[string]string{}
	for _, orientation := range []string{"landscape", "portrait"} {
		path, _ := s.wallpaperPath(orientation)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			response[orientation+"Url"] = fmt.Sprintf("/api/settings/wallpapers/%s?v=%d", orientation, info.ModTime().UnixNano())
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Service) serveWallpaper(w http.ResponseWriter, r *http.Request) {
	path, valid := s.wallpaperPath(r.PathValue("orientation"))
	if !valid {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	var header [512]byte
	n, _ := file.Read(header[:])
	contentType := detectWallpaperType(header[:n])
	if !strings.HasPrefix(contentType, "image/") {
		http.Error(w, "saved wallpaper is not an image", http.StatusUnsupportedMediaType)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "cannot read wallpaper", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.Copy(w, file)
}

func (s *Service) putWallpaper(w http.ResponseWriter, r *http.Request) {
	path, valid := s.wallpaperPath(r.PathValue("orientation"))
	if !valid {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWallpaperSize+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid wallpaper upload or file exceeds 20 MiB"})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, _, err := r.FormFile("wallpaper")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "choose an image file first"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxWallpaperSize+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot read uploaded image"})
		return
	}
	if len(data) == 0 || len(data) > maxWallpaperSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "wallpaper must be between 1 byte and 20 MiB"})
		return
	}
	contentType := detectWallpaperType(data[:min(len(data), 512)])
	if !supportedWallpaperType(contentType) {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "wallpaper must be JPEG, PNG, WebP, GIF, or AVIF"})
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot create wallpaper directory"})
		return
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".wallpaper-*.tmp")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot save wallpaper"})
		return
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot secure wallpaper file"})
		return
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot write wallpaper file"})
		return
	}
	if err := temporary.Close(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot finish wallpaper file"})
		return
	}
	if err := replaceWallpaper(temporaryPath, path); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot install wallpaper file"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": fmt.Sprintf("/api/settings/wallpapers/%s?v=%d", r.PathValue("orientation"), time.Now().UnixNano())})
}

func (s *Service) deleteWallpaper(w http.ResponseWriter, r *http.Request) {
	path, valid := s.wallpaperPath(r.PathValue("orientation"))
	if !valid {
		http.NotFound(w, r)
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot remove wallpaper"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func supportedWallpaperType(contentType string) bool {
	switch contentType {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/avif":
		return true
	default:
		return false
	}
}

func detectWallpaperType(data []byte) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		brand := string(data[8:12])
		if brand == "avif" || brand == "avis" {
			return "image/avif"
		}
	}
	return http.DetectContentType(data)
}

func replaceWallpaper(source, target string) error {
	backup := target + ".previous"
	_ = os.Remove(backup)
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(source, target); err != nil {
		if _, statErr := os.Stat(backup); statErr == nil {
			_ = os.Rename(backup, target)
		}
		return err
	}
	_ = os.Remove(backup)
	return nil
}
