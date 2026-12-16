package handler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gin-gonic/gin/binding"
)

func TestUploadInitRequiresExplicitFileSize(t *testing.T) {
	for _, tc := range []struct {
		extra string
		valid bool
	}{
		{`"fileSize":42`, true},
		{`"streaming":true,"fileSize":0`, true},
		{`"streaming":true`, false},
		{`"streaming":true,"fileSize":null`, false},
		{`"fileSize":-1`, false},
	} {
		payload := `{"libraryId":3,"parentId":10,"strictParent":true,"storageProvider":"test","fileName":"clip.mp4",` + tc.extra + `}`
		var req initUploadRequest
		err := json.NewDecoder(strings.NewReader(payload)).Decode(&req)
		if err == nil {
			err = binding.Validator.ValidateStruct(&req)
		}
		if (err == nil) != tc.valid {
			t.Fatalf("%s: %v", tc.extra, err)
		}
	}
}
