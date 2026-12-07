package api

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/SkylerGodfrey/magicmirror-agent/internal/gymphotos"
	"github.com/SkylerGodfrey/magicmirror-agent/internal/photos"
	"github.com/gin-gonic/gin"
)

// Gymnastics photo routes for the MMM-UtahGymnastics photo slot. Unlike the
// slideshow routes, none of these restart MagicMirror: the module watches
// its folder and reloads manifest.json by itself.

// gymUploadBytes leaves room for the form fields around an 8 MB photo.
const gymUploadBytes = gymphotos.MaxBytes + (1 << 20)

var gymSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

func gymFileName(name string) string {
	slug := strings.Trim(gymSlugChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" {
		slug = "photo"
	}
	return slug + ".png"
}

func (s *Server) listGymPhotos(c *gin.Context) {
	m, err := s.gymManifest.Load()
	if err != nil {
		gymError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": m.Items})
}

func (s *Server) uploadGymPhoto(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, gymUploadBytes)
	file, _, err := c.Request.FormFile("photo")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That photo was too large or the upload was cut short. Try again."})
		return
	}
	defer file.Close()

	name := strings.TrimSpace(c.PostForm("name"))
	role := strings.TrimSpace(c.PostForm("role"))
	kind := c.PostForm("kind")
	if kind == "" {
		kind = "athlete"
	}
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Add the athlete's or coach's name."})
		return
	}
	if kind != "athlete" && kind != "coach" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Choose athlete or coach."})
		return
	}

	data, warnings, err := gymphotos.Prepare(file)
	if err != nil {
		gymError(c, err)
		return
	}
	saved, err := s.gymPhotoStore.Save(gymFileName(name), bytes.NewReader(data))
	if err != nil {
		gymError(c, err)
		return
	}

	var created gymphotos.Entry
	_, err = s.gymManifest.Update(func(m *gymphotos.Manifest) error {
		created = gymphotos.Entry{
			File: saved.Name, Name: name, Role: role, Kind: kind, Enabled: true,
			Order: m.NextOrder(), UploadedAt: time.Now().UTC(),
		}
		m.Items = append(m.Items, created)
		return nil
	})
	if err != nil {
		// Don't leave a file the manifest doesn't know about.
		if delErr := s.gymPhotoStore.Delete(saved.Name); delErr != nil {
			log.Printf("portal gym photos: cleanup of %s failed: %v", saved.Name, delErr)
		}
		gymError(c, err)
		return
	}
	if warnings == nil {
		warnings = []string{}
	}
	c.JSON(http.StatusCreated, gin.H{"entry": created, "warnings": warnings})
}

type gymPhotoPatch struct {
	Name           *string `json:"name"`
	Role           *string `json:"role"`
	Kind           *string `json:"kind"`
	GID            *int    `json:"gid"`
	ClearGID       bool    `json:"clearGid"`
	Enabled        *bool   `json:"enabled"`
	CaptionBakedIn *bool   `json:"captionBakedIn"`
}

func (s *Server) updateGymPhoto(c *gin.Context) {
	var patch gymPhotoPatch
	if err := c.ShouldBindJSON(&patch); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That change couldn't be read."})
		return
	}
	file := c.Param("file")
	var updated gymphotos.Entry
	_, err := s.gymManifest.Update(func(m *gymphotos.Manifest) error {
		i := m.Find(file)
		if i < 0 {
			return gymphotos.ErrNotFound
		}
		e := &m.Items[i]
		if patch.Name != nil {
			if strings.TrimSpace(*patch.Name) == "" {
				return errors.New("Add the athlete's or coach's name.")
			}
			e.Name = strings.TrimSpace(*patch.Name)
		}
		if patch.Role != nil {
			e.Role = strings.TrimSpace(*patch.Role)
		}
		if patch.Kind != nil {
			e.Kind = *patch.Kind
		}
		if patch.ClearGID {
			e.GID = nil
		} else if patch.GID != nil {
			e.GID = patch.GID
		}
		if patch.Enabled != nil {
			e.Enabled = *patch.Enabled
		}
		if patch.CaptionBakedIn != nil {
			e.CaptionBakedIn = *patch.CaptionBakedIn
		}
		updated = *e
		return nil
	})
	if err != nil {
		gymError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"entry": updated})
}

func (s *Server) orderGymPhotos(c *gin.Context) {
	var body struct {
		Files []string `json:"files"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "That order couldn't be read."})
		return
	}
	m, err := s.gymManifest.Update(func(m *gymphotos.Manifest) error {
		if len(body.Files) != len(m.Items) {
			return errGymOrderMismatch
		}
		seen := map[string]bool{}
		for pos, f := range body.Files {
			i := m.Find(f)
			if i < 0 || seen[f] {
				return errGymOrderMismatch
			}
			seen[f] = true
			m.Items[i].Order = pos + 1
		}
		return nil
	})
	if err != nil {
		gymError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": m.Items})
}

func (s *Server) deleteGymPhoto(c *gin.Context) {
	file := c.Param("file")
	_, err := s.gymManifest.Update(func(m *gymphotos.Manifest) error {
		i := m.Find(file)
		if i < 0 {
			return gymphotos.ErrNotFound
		}
		m.Items = append(m.Items[:i], m.Items[i+1:]...)
		return nil
	})
	if err != nil {
		gymError(c, err)
		return
	}
	if err := s.gymPhotoStore.Delete(file); err != nil && !errors.Is(err, photos.ErrNotFound) {
		log.Printf("portal gym photos: deleting %s: %v", file, err)
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) serveGymPhoto(c *gin.Context) {
	path, err := s.gymPhotoStore.OriginalPath(c.Param("file"))
	if err != nil {
		gymError(c, err)
		return
	}
	c.Header("Cache-Control", "max-age=60")
	c.File(path)
}

var errGymOrderMismatch = errors.New("order list doesn't match the photos")

func gymError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, gymphotos.ErrNotFound), errors.Is(err, photos.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "That photo is already gone. Pull to refresh."})
	case errors.Is(err, gymphotos.ErrNotPNG), errors.Is(err, photos.ErrNotAnImage):
		c.JSON(http.StatusBadRequest, gin.H{"error": "Use a PNG with the background removed."})
	case errors.Is(err, gymphotos.ErrTooLarge):
		c.JSON(http.StatusBadRequest, gin.H{"error": "That photo is too large (8 MB and 40 megapixels at most)."})
	case errors.Is(err, gymphotos.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, errGymOrderMismatch):
		c.JSON(http.StatusBadRequest, gin.H{"error": "The photo list changed. Pull to refresh and try again."})
	case errors.Is(err, photos.ErrStorage):
		log.Printf("portal gym photos: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "The mirror couldn't save that change. Try again in a minute."})
	default:
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "That photo is too large (8 MB at most)."})
			return
		}
		if strings.HasPrefix(err.Error(), "Add ") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		log.Printf("portal gym photos: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "The mirror couldn't save that change. Try again in a minute."})
	}
}

func (s *Server) registerGymPhotoRoutes(portalAPI *gin.RouterGroup) {
	portalAPI.GET("/gym/photos", s.listGymPhotos)
	portalAPI.POST("/gym/photos", s.uploadGymPhoto)
	portalAPI.PUT("/gym/photos/:file", s.updateGymPhoto)
	portalAPI.DELETE("/gym/photos/:file", s.deleteGymPhoto)
	portalAPI.PUT("/gym/photos-order", s.orderGymPhotos)
	s.router.GET("/portal/gym/photos/:file", s.serveGymPhoto)
}
