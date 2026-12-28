package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/pdfdoc"
)

// A brochure's PDF is the upload purpose "document" (uploads.go: POST /uploads, direct to S3 when the page
// store is S3), and also POST /documents (multipart), like POST /images for images.
func init() {
	// Shrinks: without its PDF (and with it cleaned up) a document stores less than the upload, so the quota
	// is checked by StoreDocument on what is actually stored.
	registerUploadPurpose(landingpage.UploadDocument, uploadPurpose{Shrinks: true, Process: processDocumentUpload})
}

// uploadDocument is POST /documents?ref=download: a multipart PDF for the active org (ref as in /uploads).
func uploadDocument(c *gin.Context) {
	org := authzOf(c).OwnerOrg()
	if org == nil {
		abort(c, http.StatusForbidden, "an active organization is required to upload documents")
		return
	}
	fileHeader, content, ok := readUploadedFile(c, org)
	if !ok {
		return
	}
	processDocumentUpload(c, uploadedFile{Org: *org, Ref: c.Query("ref"), Filename: fileHeader.Filename, Content: content})
}

// processDocumentUpload renders an uploaded PDF (docs/BROCHURE.md) into page images, stores them (with the
// PDF when the client asks to keep it), and answers the document as the JSON string a page's config keeps. It waits for the rendering
// (~0.5 s a page). The storage quota is checked up front on the PDF and again on the PDF plus its images.
func processDocumentUpload(c *gin.Context, f uploadedFile) {
	pages, err := pdfdoc.Render(c.Request.Context(), f.Content)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	// ref "download": keep the PDF for visitors to download (the page's "pdfDownload"), cleaned up first;
	// otherwise only the page images are stored.
	keep := f.Ref == landingpage.DocumentKeepPDF
	pdf := f.Content
	if keep {
		pdf = pdfdoc.Optimize(c.Request.Context(), pdf)
	}
	doc, err := landingpage.StoreDocument(c.Request.Context(), f.Org, f.Filename, pdf, keep, pages, pdfdoc.Widths)
	respond(c, http.StatusCreated, gin.H{"document": doc, "pages": len(pages)}, err)
}
