package httpapi

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
)

// Uploads (docs/UPLOADS.md). Every kind of uploaded file is an upload purpose: one function that processes
// the file's bytes, shared by both ways a file arrives:
//
//	POST /uploads                multipart is not possible (S3 page store): {purpose, ref?, filename, size, contentType}
//	                             → {direct:true, id, url, method, headers, expiresAt}: PUT the file to url, then
//	POST /uploads/:id/complete   → the purpose's response (e.g. {path} for an image)
//	                             With a filesystem store (the standalone server) POST /uploads answers {direct:false}:
//	POST /uploads/file?purpose=&ref=   multipart "file" → the purpose's response
//
// The older per-purpose multipart endpoints (POST /images, POST /shorturls/:id/preview/image) run the same
// processing.

// uploadedFile is a received file, from either path, within the plan's per-file limit.
type uploadedFile struct {
	Org      uuid.UUID
	Ref      string // what the purpose needs besides the file (e.g. the link of a preview image), as the client sent it
	Filename string
	Content  []byte
}

// uploadPurpose is one kind of upload.
type uploadPurpose struct {
	// Shrinks: the stored file is smaller than the uploaded one (images are shrunk), so the storage quota is
	// checked by Process on the stored size only, not up front on the declared size.
	Shrinks bool
	// Authorize, when set, checks that the caller may upload for ref before anything is uploaded (Process
	// checks again); it has responded when it returns false.
	Authorize func(c *gin.Context, ref string) bool
	// Process stores (or otherwise uses) the file and writes the response.
	Process func(c *gin.Context, f uploadedFile)
}

var uploadPurposes = map[string]uploadPurpose{}

// registerUploadPurpose adds a kind of upload, reachable at POST /uploads{,/:id/complete,/file} as purpose name.
func registerUploadPurpose(name string, p uploadPurpose) {
	if _, dup := uploadPurposes[name]; dup || p.Process == nil {
		panic("upload purpose registered twice or without Process: " + name)
	}
	uploadPurposes[name] = p
}

func init() {
	registerUploadPurpose(landingpage.UploadImage, uploadPurpose{Shrinks: true, Process: processImageUpload})
	registerUploadPurpose(landingpage.UploadPreview, uploadPurpose{Shrinks: true, Authorize: authorizePreviewUpload, Process: processPreviewUpload})
}

func registerUploadRoutes(router gin.IRouter) {
	router.POST("/uploads", func(c *gin.Context) {
		if requireActiveOrg(c) {
			startUpload(c)
		}
	})
	router.POST("/uploads/file", func(c *gin.Context) {
		if requireActiveOrg(c) {
			uploadMultipart(c)
		}
	})
	router.POST("/uploads/:id/complete", func(c *gin.Context) {
		if requireActiveOrg(c) {
			completeUpload(c)
		}
	})
}

// uploadOrg is the organization an upload is stored for (the active one); false when there is none (it has responded).
func uploadOrg(c *gin.Context) (uuid.UUID, bool) {
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusForbidden, "an active organization is required to upload files")
		return uuid.Nil, false
	}
	return *org, true
}

// purposeOf looks a purpose up; false when it is unknown (it has responded).
func purposeOf(c *gin.Context, name string) (uploadPurpose, bool) {
	p, ok := uploadPurposes[name]
	if !ok {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: unknown upload purpose %q", service.ErrValidation, name))
	}
	return p, ok
}

// startUpload checks a declared file against the plan and, with an S3 store, presigns its direct upload.
func startUpload(c *gin.Context) {
	org, ok := uploadOrg(c)
	if !ok {
		return
	}
	var body struct {
		Purpose     string `json:"purpose"`
		Ref         string `json:"ref"`
		Filename    string `json:"filename"`
		Size        int64  `json:"size"`
		ContentType string `json:"contentType"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: %w", service.ErrValidation, err))
		return
	}
	p, ok := purposeOf(c, body.Purpose)
	if !ok {
		return
	}
	if body.Size <= 0 || len(body.Ref) > 255 {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: size must be positive and ref at most 255 characters", service.ErrValidation))
		return
	}
	if p.Authorize != nil && !p.Authorize(c, body.Ref) {
		return
	}
	ctx := c.Request.Context()
	maxMB, _, err := landingpage.UploadLimits(ctx, &org)
	if err == nil {
		err = landingpage.CheckFileSize(body.Size, maxMB)
	}
	if err == nil && !p.Shrinks {
		err = landingpage.CheckStorage(ctx, &org, body.Size, "")
	}
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	user := principalOf(c).ID
	var userID *uuid.UUID
	if user != uuid.Nil {
		userID = &user
	}
	up, err := landingpage.StartDirectUpload(ctx, org, userID, body.Purpose, body.Ref, body.Filename, body.ContentType, body.Size)
	switch {
	case err != nil:
		respond(c, http.StatusOK, nil, err)
	case up == nil:
		respond(c, http.StatusOK, gin.H{"direct": false}, nil)
	default:
		respond(c, http.StatusCreated, gin.H{"direct": true, "id": up.ID, "url": up.URL, "method": up.Method, "headers": up.Headers, "expiresAt": up.ExpiresAt}, nil)
	}
}

// completeUpload processes a file the client has PUT to its presigned URL.
func completeUpload(c *gin.Context) {
	org, ok := uploadOrg(c)
	if !ok {
		return
	}
	id, err := uuid.FromString(c.Param("id"))
	if err != nil {
		respond(c, http.StatusOK, nil, fmt.Errorf("%w: unknown upload", service.ErrNotFound))
		return
	}
	ctx := c.Request.Context()
	maxMB, _, err := landingpage.UploadLimits(ctx, &org)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	pending, content, err := landingpage.ClaimDirectUpload(ctx, id, org, maxMB)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	p, ok := purposeOf(c, pending.Purpose)
	if !ok {
		return
	}
	p.Process(c, uploadedFile{Org: org, Ref: pending.Ref, Filename: pending.Filename, Content: content})
}

// uploadMultipart takes a file posted to the API (the filesystem store, or any client that prefers it).
func uploadMultipart(c *gin.Context) {
	org, ok := uploadOrg(c)
	if !ok {
		return
	}
	p, ok := purposeOf(c, c.Query("purpose"))
	if !ok {
		return
	}
	ref := c.Query("ref")
	if p.Authorize != nil && !p.Authorize(c, ref) {
		return
	}
	fileHeader, content, ok := readUploadedFile(c, &org)
	if !ok {
		return
	}
	p.Process(c, uploadedFile{Org: org, Ref: ref, Filename: landingpage.CleanFilename(fileHeader.Filename), Content: content})
}

// processImageUpload stores a page image and answers {path} (201).
func processImageUpload(c *gin.Context, f uploadedFile) {
	path, err := landingpage.StoreImage(c.Request.Context(), f.Org, f.Filename, f.Content)
	respond(c, http.StatusCreated, gin.H{"path": path}, err)
}

// authorizePreviewUpload: ref is the link (key or id) whose custom preview image is uploaded; its creator or
// an organization admin may.
func authorizePreviewUpload(c *gin.Context, ref string) bool {
	_, ok := editableShortURLPreviewOf(c, ref)
	return ok
}

// processPreviewUpload sets a link's custom preview image and answers the link's preview state (200).
func processPreviewUpload(c *gin.Context, f uploadedFile) {
	su, ok := editableShortURLPreviewOf(c, f.Ref)
	if !ok {
		return
	}
	setCustomPreviewImage(c, su, f.Content)
}
