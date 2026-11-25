// Copyright (C) 2025 Petr Malik
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at <https://mozilla.org/MPL/2.0/>.

package config

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/petmal/mindtrial/pkg/testutils"
	"github.com/petmal/mindtrial/pkg/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestURI_Parse(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantErr   bool
		requireOs string
	}{
		{
			name:    "empty string",
			raw:     "",
			wantErr: true,
		},
		{
			name:    "local file path",
			raw:     "path/to/file.txt",
			wantErr: false,
		},
		{
			name:      "absolute windows path",
			raw:       "D:\\projects\\mindtrial\\data.txt",
			wantErr:   false,
			requireOs: "windows", // NOTE: This test should fail on non-Windows systems.
		},
		{
			name:    "relative windows path",
			raw:     "..\\config\\file.txt",
			wantErr: false,
		},
		{
			name:    "windows path UNC",
			raw:     `\\server\share\file.txt`,
			wantErr: false,
		},
		{
			name:    "file scheme",
			raw:     "file:///path/to/file.txt",
			wantErr: false,
		},
		{
			name:    "http scheme",
			raw:     "http://example.com/file.txt",
			wantErr: false,
		},
		{
			name:    "https scheme",
			raw:     "https://example.com/file.txt",
			wantErr: false,
		},
		{
			name:    "unsupported scheme",
			raw:     "ftp://example.com/file.txt",
			wantErr: true,
		},
		{
			name:    "invalid URI",
			raw:     "://invalid",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var u URI
			err := u.Parse(tt.raw)

			if tt.wantErr || (tt.requireOs != "" && tt.requireOs != runtime.GOOS) {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrInvalidURI)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.raw, u.String())
			}
		})
	}
}

func TestURI_UnmarshalYAML(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		want    string
		wantErr bool
	}{
		{
			name:    "valid local path",
			yaml:    "path/to/file.txt",
			want:    "path/to/file.txt",
			wantErr: false,
		},
		{
			name:    "valid http URL",
			yaml:    "http://example.com/file.txt",
			want:    "http://example.com/file.txt",
			wantErr: false,
		},
		{
			name:    "unsupported scheme",
			yaml:    "ftp://example.com/file.txt",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got URI
			err := yaml.Unmarshal([]byte(tt.yaml), &got)

			if tt.wantErr {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrInvalidTaskProperty)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.want, got.String())
			}
		})
	}
}

func TestURI_MarshalYAML(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "local file path",
			raw:  "path/to/file.txt",
			want: "path/to/file.txt",
		},
		{
			name: "http URL",
			raw:  "http://example.com/file.txt",
			want: "http://example.com/file.txt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var u URI
			err := u.Parse(tt.raw)
			require.NoError(t, err)

			result, err := u.MarshalYAML()
			require.NoError(t, err)
			assert.Equal(t, tt.want, result)
		})
	}
}

func TestURI_IsLocalFile(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		expected bool
	}{
		{
			name:     "empty scheme",
			raw:      "path/to/file.txt",
			expected: true,
		},
		{
			name:     "file scheme",
			raw:      "file:///path/to/file.txt",
			expected: true,
		},
		{
			name:     "http scheme",
			raw:      "http://example.com/file.txt",
			expected: false,
		},
		{
			name:     "https scheme",
			raw:      "https://example.com/file.txt",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var u URI
			err := u.Parse(tt.raw)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, u.IsLocalFile())
		})
	}
}

func TestURI_IsRemoteFile(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		expected bool
	}{
		{
			name:     "empty scheme",
			raw:      "path/to/file.txt",
			expected: false,
		},
		{
			name:     "file scheme",
			raw:      "file:///path/to/file.txt",
			expected: false,
		},
		{
			name:     "http scheme",
			raw:      "http://example.com/file.txt",
			expected: true,
		},
		{
			name:     "https scheme",
			raw:      "https://example.com/file.txt",
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var u URI
			err := u.Parse(tt.raw)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, u.IsRemoteFile())
		})
	}
}

func TestURI_Path(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		basePath string
		expected string
	}{
		{
			name:     "empty scheme",
			raw:      filepath.Join("path", "to", "file.txt"),
			basePath: "",
			expected: filepath.Join("path", "to", "file.txt"),
		},
		{
			name:     "empty scheme with basePath",
			raw:      filepath.Join("path", "to", "file.txt"),
			basePath: os.TempDir(),
			expected: filepath.Join(os.TempDir(), "path", "to", "file.txt"),
		},
		{
			name:     "file scheme",
			raw:      "file:///path/to/file.txt",
			basePath: "",
			expected: "/path/to/file.txt",
		},
		{
			name:     "http scheme",
			raw:      "http://example.com/file.txt",
			basePath: "",
			expected: "http://example.com/file.txt",
		},
		{
			name:     "absolute path with basePath",
			raw:      filepath.Join(os.TempDir(), "path", "to", "file.txt"),
			basePath: filepath.Join(os.TempDir(), "base"),
			expected: filepath.Join(os.TempDir(), "path", "to", "file.txt"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var u URI
			err := u.Parse(tt.raw)
			require.NoError(t, err)

			assert.Equal(t, tt.expected, u.Path(tt.basePath))
		})
	}
}

func TestURI_Ext(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		expected  string
		requireOs string
	}{
		{
			name:     "relative local path",
			raw:      filepath.Join("path", "to", "file.txt"),
			expected: ".txt",
		},
		{
			name:     "local path without extension",
			raw:      filepath.Join("path", "to", "file"),
			expected: "",
		},
		{
			name:      "absolute windows path",
			raw:       `D:\projects\mindtrial\data.txt`,
			expected:  ".txt",
			requireOs: "windows", // NOTE: drive-letter paths only parse as local files on Windows.
		},
		{
			name:     "relative windows path",
			raw:      `..\config\file.txt`,
			expected: ".txt",
		},
		{
			name:     "file scheme",
			raw:      "file:///path/to/file.txt",
			expected: ".txt",
		},
		{
			name:     "file scheme with query",
			raw:      "file:///path/to/report.pdf?version=2",
			expected: ".pdf",
		},
		{
			name:     "local path with fragment character",
			raw:      filepath.Join("path", "to", "file#1.txt"),
			expected: ".txt",
		},
		{
			name:     "remote URL",
			raw:      "https://example.com/assets/report.pdf",
			expected: ".pdf",
		},
		{
			name:     "remote URL with query",
			raw:      "https://example.com/assets/report.pdf?token=abc",
			expected: ".pdf",
		},
		{
			name:     "remote URL with fragment",
			raw:      "https://example.com/assets/report.pdf#page=2",
			expected: ".pdf",
		},
		{
			name:     "remote URL without extension",
			raw:      "https://example.com/assets/report?format=pdf",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.requireOs != "" && tt.requireOs != runtime.GOOS {
				t.Skipf("test requires %s", tt.requireOs)
			}

			var u URI
			require.NoError(t, u.Parse(tt.raw))

			assert.Equal(t, tt.expected, u.Ext())
		})
	}
}

func TestTaskFile_Validate(t *testing.T) {
	tests := []struct {
		name    string
		file    TaskFile
		errType error
	}{
		{
			name:    "valid local file",
			file:    createMockTaskFile(t, testutils.CreateMockFile(t, "valid-*.txt", []byte("test content")), ""),
			errType: nil,
		},
		{
			name:    "non-existent file",
			file:    createMockTaskFile(t, filepath.Join(os.TempDir(), "nonexistent.txt"), ""),
			errType: ErrAccessFile,
		},
		{
			name:    "directory instead of file",
			file:    createMockTaskFile(t, os.TempDir(), ""),
			errType: ErrAccessFile,
		},
		{
			name:    "remote file (no validation)",
			file:    createMockTaskFile(t, "http://example.com/file.txt", ""),
			errType: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.file.Validate()

			if tt.errType != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tt.errType)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestTaskFile_Content(t *testing.T) {
	// Create a temporary file
	localFileContent := []byte("local file content")
	localFilePath := testutils.CreateMockFile(t, "local-*.txt", localFileContent)

	remoteContent := []byte("remote file content")
	responses := map[string]testutils.MockHTTPResponse{
		"/success": {
			StatusCode: http.StatusOK,
			Content:    remoteContent,
		},
		"/error": {
			StatusCode: http.StatusNotFound,
		},
		"/timeout": {
			StatusCode: http.StatusOK,
			Content:    remoteContent,
			Delay:      100 * time.Millisecond, // shorter than test timeout but long enough to detect
		},
	}
	server := testutils.CreateMockServer(t, responses)
	defer server.Close()

	successURL := server.URL + "/success"
	errorURL := server.URL + "/error"

	tests := []struct {
		name        string
		file        TaskFile
		wantContent []byte
		wantErr     bool
	}{
		{
			name:        "local file content",
			file:        createMockTaskFile(t, localFilePath, ""),
			wantContent: localFileContent,
			wantErr:     false,
		},
		{
			name:        "remote file content",
			file:        createMockTaskFile(t, successURL, ""),
			wantContent: remoteContent,
			wantErr:     false,
		},
		{
			name:    "remote file error",
			file:    createMockTaskFile(t, errorURL, ""),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content, err := tt.file.Content(context.Background())

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.wantContent, content)
			}
		})
	}
}

func createMockTaskFile(t *testing.T, uri string, mimeType string) (taskFile TaskFile) {
	require.NoError(t, yaml.Unmarshal(fmt.Appendf(nil, "name: %s\nuri: %s\ntype: %s", uri, uri, mimeType), &taskFile))
	return taskFile
}

func TestTaskFile_Base64(t *testing.T) {
	localFileContent := []byte("local file content")
	localFilePath := testutils.CreateMockFile(t, "local-*.txt", localFileContent)

	expectedBase64 := base64.StdEncoding.EncodeToString(localFileContent)

	tests := []struct {
		name        string
		file        TaskFile
		wantContent string
		wantErr     bool
	}{
		{
			name:        "local file to base64",
			file:        createMockTaskFile(t, localFilePath, ""),
			wantContent: expectedBase64,
			wantErr:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content, err := tt.file.Base64(context.Background())

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.wantContent, content)
			}
		})
	}
}

func TestTaskFile_TypeValue(t *testing.T) {
	textContent := []byte("text content")
	textFilePath := testutils.CreateMockFile(t, "test-*.txt", textContent)

	pngHeader := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52}
	pngFilePath := testutils.CreateMockFile(t, "test-*.png", pngHeader)

	tests := []struct {
		name         string
		file         TaskFile
		expectedType string
		wantErr      bool
	}{
		{
			name:         "explicit type",
			file:         createMockTaskFile(t, textFilePath, "text/custom"),
			expectedType: "text/custom",
			wantErr:      false,
		},
		{
			name:         "infer from extension",
			file:         createMockTaskFile(t, textFilePath, "text/plain; charset=utf-8"),
			expectedType: "text/plain; charset=utf-8",
			wantErr:      false,
		},
		{
			name:         "infer from content",
			file:         createMockTaskFile(t, pngFilePath, ""),
			expectedType: "image/png",
			wantErr:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mimeType, err := tt.file.TypeValue(context.Background())

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedType, mimeType)
			}
		})
	}
}

func TestNormalizeMIMEType(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "simple lower", input: "text/plain", want: "text/plain"},
		{name: "with charset", input: "text/plain; charset=utf-8", want: "text/plain"},
		{name: "upper case", input: "Text/Plain; Charset=UTF-8", want: "text/plain"},
		{name: "with spaces", input: "  application/pdf  ", want: "application/pdf"},
		{name: "malformed fallback", input: "not-a-mime", want: "not-a-mime"},
		{name: "image with charset", input: "image/jpeg; charset=utf-8", want: "image/jpeg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, NormalizeMIMEType(tt.input))
		})
	}
}

func TestTaskFile_GetDataURL(t *testing.T) {
	localFileContent := []byte("local file content")
	localFilePath := testutils.CreateMockFile(t, "local-*.txt", localFileContent)

	base64Content := base64.StdEncoding.EncodeToString(localFileContent)

	tests := []struct {
		name            string
		file            TaskFile
		expectedDataURL string
		wantErr         bool
	}{
		{
			// The inferred "text/plain; charset=utf-8" must be normalized: a raw space is
			// invalid in a data URL and providers match the bare media type.
			name:            "create data URL from file",
			file:            createMockTaskFile(t, localFilePath, ""),
			expectedDataURL: "data:text/plain;base64," + base64Content,
			wantErr:         false,
		},
		{
			name:            "create data URL with explicit type",
			file:            createMockTaskFile(t, localFilePath, "application/custom"),
			expectedDataURL: "data:application/custom;base64," + base64Content,
			wantErr:         false,
		},
		{
			name:            "create data URL with explicit parameterized type",
			file:            createMockTaskFile(t, localFilePath, "text/html; charset=utf-8"),
			expectedDataURL: "data:text/html;base64," + base64Content,
			wantErr:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dataURL, err := tt.file.GetDataURL(context.Background())

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedDataURL, dataURL)
			}
		})
	}
}

func TestTaskFile_UnmarshalYAML(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantURI string
		wantErr bool
	}{
		{
			name: "valid task file",
			yaml: `name: image-file
uri: http://example.com/file.txt
type: text/plain`,
			wantURI: "http://example.com/file.txt",
			wantErr: false,
		},
		{
			name: "invalid URI scheme",
			yaml: `name: file
uri: ftp://example.com/file.txt
type: text/plain`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var taskFile TaskFile
			err := yaml.Unmarshal([]byte(tt.yaml), &taskFile)

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.wantURI, taskFile.URI.String())
				// Check that content functions were initialized.
				assert.NotNil(t, taskFile.content)
				assert.NotNil(t, taskFile.base64)
				assert.NotNil(t, taskFile.typeValue)
			}
		})
	}
}

func TestDownloadFile(t *testing.T) {
	expectedContent := []byte("test content")
	responses := map[string]testutils.MockHTTPResponse{
		"/success": {
			StatusCode: http.StatusOK,
			Content:    expectedContent,
		},
		"/error": {
			StatusCode: http.StatusNotFound,
		},
		"/timeout": {
			StatusCode: http.StatusOK,
			Content:    expectedContent,
			Delay:      100 * time.Millisecond, // shorter than test timeout but long enough to detect
		},
	}
	server := testutils.CreateMockServer(t, responses)
	defer server.Close()

	tests := []struct {
		name     string
		url      string
		timeout  time.Duration
		want     []byte
		wantErrs []error
	}{
		{
			name:     "successful download",
			url:      server.URL + "/success",
			timeout:  downloadTimeout,
			want:     expectedContent,
			wantErrs: nil,
		},
		{
			name:     "error response",
			url:      server.URL + "/error",
			timeout:  downloadTimeout,
			wantErrs: []error{ErrDownloadFile},
		},
		{
			name:     "context timeout",
			url:      server.URL + "/timeout",
			timeout:  1 * time.Millisecond, // Force timeout
			wantErrs: []error{ErrDownloadFile, context.DeadlineExceeded},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsedURL, err := url.Parse(tt.url)
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(context.Background(), tt.timeout)
			defer cancel()

			content, err := downloadFile(ctx, parsedURL)

			if tt.wantErrs != nil {
				require.Error(t, err)
				for _, wantErr := range tt.wantErrs {
					require.ErrorIs(t, err, wantErr)
				}
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.want, content)
			}
		})
	}
}

func TestTaskConfig_GetEnabledTasks(t *testing.T) {
	tests := []struct {
		name       string
		taskConfig TaskConfig
		want       []Task
	}{
		{
			name: "all tasks enabled",
			taskConfig: TaskConfig{
				Tasks: []Task{
					{
						Name:   "Task 1",
						Prompt: "Prompt 1",
					},
					{
						Name:   "Task 2",
						Prompt: "Prompt 2",
					},
				},
				Disabled: false,
			},
			want: []Task{
				{
					Name:   "Task 1",
					Prompt: "Prompt 1",
				},
				{
					Name:   "Task 2",
					Prompt: "Prompt 2",
				},
			},
		},
		{
			name: "all tasks disabled globally",
			taskConfig: TaskConfig{
				Tasks: []Task{
					{
						Name:   "Task 1",
						Prompt: "Prompt 1",
					},
					{
						Name:   "Task 2",
						Prompt: "Prompt 2",
					},
				},
				Disabled: true,
			},
			want: []Task{},
		},
		{
			name: "specific tasks disabled",
			taskConfig: TaskConfig{
				Tasks: []Task{
					{
						Name:     "Task 1",
						Prompt:   "Prompt 1",
						Disabled: testutils.Ptr(true),
					},
					{
						Name:   "Task 2",
						Prompt: "Prompt 2",
					},
					{
						Name:     "Task 3",
						Prompt:   "Prompt 3",
						Disabled: testutils.Ptr(true),
					},
				},
				Disabled: false,
			},
			want: []Task{
				{
					Name:   "Task 2",
					Prompt: "Prompt 2",
				},
			},
		},
		{
			name: "some tasks override global disabled",
			taskConfig: TaskConfig{
				Tasks: []Task{
					{
						Name:   "Task 1",
						Prompt: "Prompt 1",
					},
					{
						Name:     "Task 2",
						Prompt:   "Prompt 2",
						Disabled: testutils.Ptr(false),
					},
					{
						Name:   "Task 3",
						Prompt: "Prompt 3",
					},
				},
				Disabled: true,
			},
			want: []Task{
				{
					Name:     "Task 2",
					Prompt:   "Prompt 2",
					Disabled: testutils.Ptr(false),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.taskConfig.GetEnabledTasks()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTaskFile_SetBasePath(t *testing.T) {
	mockData := []byte("test content")
	filePath := testutils.CreateMockFile(t, "test-*.txt", mockData)
	fileDir := filepath.Dir(filePath)

	mockFile := createMockTaskFile(t, filepath.Base(filePath), "text/plain")
	assert.Empty(t, mockFile.basePath)

	mockFile.SetBasePath(fileDir)
	assert.Equal(t, fileDir, mockFile.basePath)

	data, err := mockFile.Content(context.Background())
	require.NoError(t, err)
	assert.Equal(t, mockData, data)
}

func TestTask_SetBaseFilePath(t *testing.T) {
	tests := []struct {
		name    string
		task    Task
		errType error
	}{
		{
			name: "valid local file",
			task: Task{
				Files: []TaskFile{
					createMockTaskFile(t, testutils.CreateMockFile(t, "valid-*.txt", []byte("test content")), ""),
					createMockTaskFile(t, testutils.CreateMockFile(t, "valid-*.txt", []byte("test content")), ""),
				},
			},
			errType: nil,
		},
		{
			name: "non-existent file",
			task: Task{
				Files: []TaskFile{
					createMockTaskFile(t, testutils.CreateMockFile(t, "valid-*.txt", []byte("test content")), ""),
					createMockTaskFile(t, filepath.Join(os.TempDir(), "nonexistent.txt"), ""),
				},
			},
			errType: ErrAccessFile,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.task.SetBaseFilePath(os.TempDir())

			if tt.errType != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tt.errType)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidationRulesResolution(t *testing.T) {
	tests := []struct {
		name        string
		globalRules ValidationRules
		taskRules   *ValidationRules
		expected    ValidationRules
	}{
		{
			name: "nil task rules uses global",
			globalRules: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				IgnoreWhitespace: testutils.Ptr(false),
			},
			taskRules: nil,
			expected: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				IgnoreWhitespace: testutils.Ptr(false),
			},
		},
		{
			name: "empty task rules uses global",
			globalRules: ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(true),
			},
			taskRules: &ValidationRules{},
			expected: ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(true),
			},
		},
		{
			name: "partial task override",
			globalRules: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				IgnoreWhitespace: testutils.Ptr(false),
				Judge: JudgeSelector{
					Prompt: JudgePrompt{
						Template:        testutils.Ptr("default-judge-template"),
						VerdictFormat:   testutils.Ptr(NewResponseFormat("Yes/No")),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet("Yes", "Y")),
					},
				},
			},
			taskRules: &ValidationRules{
				CaseSensitive: testutils.Ptr(true), // override only this
			},
			expected: ValidationRules{
				CaseSensitive:    testutils.Ptr(true),  // overridden
				IgnoreWhitespace: testutils.Ptr(false), // from global
				Judge: JudgeSelector{ // from global
					Prompt: JudgePrompt{
						Template:        testutils.Ptr("default-judge-template"),
						VerdictFormat:   testutils.Ptr(NewResponseFormat("Yes/No")),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet("Yes", "Y")),
					},
				},
			},
		},
		{
			name: "complete task override",
			globalRules: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				IgnoreWhitespace: testutils.Ptr(false),
			},
			taskRules: &ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(true),
			},
			expected: ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(true),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.globalRules.MergeWith(tt.taskRules)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestValidationRules_IsCaseSensitive(t *testing.T) {
	tests := []struct {
		name  string
		rules ValidationRules
		want  bool
	}{
		{
			name:  "nil case sensitive - default false",
			rules: ValidationRules{},
			want:  false,
		},
		{
			name: "explicitly case sensitive true",
			rules: ValidationRules{
				CaseSensitive: testutils.Ptr(true),
			},
			want: true,
		},
		{
			name: "explicitly case sensitive false",
			rules: ValidationRules{
				CaseSensitive: testutils.Ptr(false),
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rules.IsCaseSensitive())
		})
	}
}

func TestValidationRules_IsIgnoreWhitespace(t *testing.T) {
	tests := []struct {
		name  string
		rules ValidationRules
		want  bool
	}{
		{
			name:  "nil ignore whitespace - default false",
			rules: ValidationRules{},
			want:  false,
		},
		{
			name: "explicitly ignore whitespace true",
			rules: ValidationRules{
				IgnoreWhitespace: testutils.Ptr(true),
			},
			want: true,
		},
		{
			name: "explicitly ignore whitespace false",
			rules: ValidationRules{
				IgnoreWhitespace: testutils.Ptr(false),
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rules.IsIgnoreWhitespace())
		})
	}
}

func TestValidationRules_UseJudge(t *testing.T) {
	tests := []struct {
		name  string
		rules ValidationRules
		want  bool
	}{
		{
			name:  "no judge configuration - default false",
			rules: ValidationRules{},
			want:  false,
		},
		{
			name: "judge enabled false",
			rules: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(false),
				},
			},
			want: false,
		},
		{
			name: "judge enabled true",
			rules: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
				},
			},
			want: true,
		},
		{
			name: "judge enabled nil - default false",
			rules: ValidationRules{
				Judge: JudgeSelector{
					Name:    testutils.Ptr("test-judge"),
					Variant: testutils.Ptr("default"),
					// Enabled is nil
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rules.UseJudge())
		})
	}
}

func TestValidationRules_UseSchemaValidation(t *testing.T) {
	tests := []struct {
		name  string
		rules ValidationRules
		want  bool
	}{
		{
			name:  "nil schema validation - default false",
			rules: ValidationRules{},
			want:  false,
		},
		{
			name: "explicitly schema validation true",
			rules: ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
			want: true,
		},
		{
			name: "explicitly schema validation false",
			rules: ValidationRules{
				SchemaValidation: testutils.Ptr(false),
			},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.rules.UseSchemaValidation())
		})
	}
}

func TestValidationRules_MergeWith_SchemaValidation(t *testing.T) {
	tests := []struct {
		name     string
		base     ValidationRules
		other    *ValidationRules
		expected ValidationRules
	}{
		{
			name: "nil other preserves base schema-validation",
			base: ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
			other: nil,
			expected: ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		},
		{
			name: "other overrides base schema-validation",
			base: ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
			other: &ValidationRules{
				SchemaValidation: testutils.Ptr(false),
			},
			expected: ValidationRules{
				SchemaValidation: testutils.Ptr(false),
			},
		},
		{
			name: "other sets when base is empty",
			base: ValidationRules{},
			other: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
			expected: ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		},
		{
			name: "schema-validation merged alongside judge and normalization flags",
			base: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				SchemaValidation: testutils.Ptr(false),
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(false),
				},
			},
			other: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
			expected: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				SchemaValidation: testutils.Ptr(true),
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(false),
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.base.MergeWith(tt.other)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestValidationRules_MergeWith_JudgeField(t *testing.T) {
	tests := []struct {
		name     string
		base     ValidationRules
		other    *ValidationRules
		expected ValidationRules
	}{
		{
			name: "merge judge configurations",
			base: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("base-judge"),
					Variant: testutils.Ptr("base-variant"),
				},
			},
			other: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(false),
					Name:    testutils.Ptr("other-judge"),
					// Variant not set, should use base
				},
			},
			expected: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(false),
					Name:    testutils.Ptr("other-judge"),
					Variant: testutils.Ptr("base-variant"),
				},
			},
		},
		{
			name: "nil other preserves base judge",
			base: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("base-judge"),
					Variant: testutils.Ptr("base-variant"),
				},
			},
			other: nil,
			expected: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("base-judge"),
					Variant: testutils.Ptr("base-variant"),
				},
			},
		},
		{
			name: "empty base gets other judge",
			base: ValidationRules{},
			other: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("other-judge"),
					Variant: testutils.Ptr("other-variant"),
				},
			},
			expected: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("other-judge"),
					Variant: testutils.Ptr("other-variant"),
				},
			},
		},
		{
			name: "combine all validation rule fields including judge",
			base: ValidationRules{
				CaseSensitive:    testutils.Ptr(false),
				IgnoreWhitespace: testutils.Ptr(false),
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("base-judge"),
				},
			},
			other: &ValidationRules{
				CaseSensitive: testutils.Ptr(true),
				Judge: JudgeSelector{
					Variant: testutils.Ptr("other-variant"),
				},
			},
			expected: ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(false),
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("base-judge"),
					Variant: testutils.Ptr("other-variant"),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.base.MergeWith(tt.other)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestJudgeSelector_IsEnabled(t *testing.T) {
	tests := []struct {
		name     string
		selector JudgeSelector
		want     bool
	}{
		{
			name:     "nil enabled - default false",
			selector: JudgeSelector{},
			want:     false,
		},
		{
			name: "explicitly enabled true",
			selector: JudgeSelector{
				Enabled: testutils.Ptr(true),
			},
			want: true,
		},
		{
			name: "explicitly enabled false",
			selector: JudgeSelector{
				Enabled: testutils.Ptr(false),
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.selector.IsEnabled())
		})
	}
}

func TestJudgeSelector_GetName(t *testing.T) {
	tests := []struct {
		name     string
		selector JudgeSelector
		want     string
	}{
		{
			name:     "nil name - returns empty string",
			selector: JudgeSelector{},
			want:     "",
		},
		{
			name: "has name",
			selector: JudgeSelector{
				Name: testutils.Ptr("test-judge"),
			},
			want: "test-judge",
		},
		{
			name: "empty name",
			selector: JudgeSelector{
				Name: testutils.Ptr(""),
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.selector.GetName())
		})
	}
}

func TestJudgeSelector_GetVariant(t *testing.T) {
	tests := []struct {
		name     string
		selector JudgeSelector
		want     string
	}{
		{
			name:     "nil variant - returns empty string",
			selector: JudgeSelector{},
			want:     "",
		},
		{
			name: "has variant",
			selector: JudgeSelector{
				Variant: testutils.Ptr("fast"),
			},
			want: "fast",
		},
		{
			name: "empty variant",
			selector: JudgeSelector{
				Variant: testutils.Ptr(""),
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.selector.GetVariant())
		})
	}
}

func TestJudgeSelector_MergeWith(t *testing.T) {
	tests := []struct {
		name     string
		base     JudgeSelector
		other    JudgeSelector
		expected JudgeSelector
	}{
		{
			name:     "empty base and other",
			base:     JudgeSelector{},
			other:    JudgeSelector{},
			expected: JudgeSelector{},
		},
		{
			name: "base has all fields, other empty",
			base: JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("base-judge"),
				Variant: testutils.Ptr("base-variant"),
			},
			other: JudgeSelector{},
			expected: JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("base-judge"),
				Variant: testutils.Ptr("base-variant"),
			},
		},
		{
			name: "base empty, other has all fields",
			base: JudgeSelector{},
			other: JudgeSelector{
				Enabled: testutils.Ptr(false),
				Name:    testutils.Ptr("other-judge"),
				Variant: testutils.Ptr("other-variant"),
			},
			expected: JudgeSelector{
				Enabled: testutils.Ptr(false),
				Name:    testutils.Ptr("other-judge"),
				Variant: testutils.Ptr("other-variant"),
			},
		},
		{
			name: "other overrides base fields",
			base: JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("base-judge"),
				Variant: testutils.Ptr("base-variant"),
			},
			other: JudgeSelector{
				Enabled: testutils.Ptr(false),
				Name:    testutils.Ptr("other-judge"),
				Variant: testutils.Ptr("other-variant"),
			},
			expected: JudgeSelector{
				Enabled: testutils.Ptr(false),
				Name:    testutils.Ptr("other-judge"),
				Variant: testutils.Ptr("other-variant"),
			},
		},
		{
			name: "partial override - only some fields in other",
			base: JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("base-judge"),
				Variant: testutils.Ptr("base-variant"),
			},
			other: JudgeSelector{
				Enabled: testutils.Ptr(false),
				// Name and Variant not set, should preserve base values.
			},
			expected: JudgeSelector{
				Enabled: testutils.Ptr(false),
				Name:    testutils.Ptr("base-judge"),
				Variant: testutils.Ptr("base-variant"),
			},
		},
		{
			name: "partial override - different combination",
			base: JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("base-judge"),
				Variant: testutils.Ptr("base-variant"),
			},
			other: JudgeSelector{
				Name:    testutils.Ptr("other-judge"),
				Variant: testutils.Ptr("other-variant"),
				// Enabled not set, should preserve base value.
			},
			expected: JudgeSelector{
				Enabled: testutils.Ptr(true),
				Name:    testutils.Ptr("other-judge"),
				Variant: testutils.Ptr("other-variant"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.base.MergeWith(tt.other)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSystemPrompt_MergeWith(t *testing.T) {
	tests := []struct {
		name  string
		base  SystemPrompt
		other *SystemPrompt
		want  SystemPrompt
	}{
		{
			name:  "other nil, base value set",
			base:  SystemPrompt{Template: testutils.Ptr("base")},
			other: nil,
			want:  SystemPrompt{Template: testutils.Ptr("base")},
		},
		{
			name:  "other nil template, base value set",
			base:  SystemPrompt{Template: testutils.Ptr("base")},
			other: &SystemPrompt{},
			want:  SystemPrompt{Template: testutils.Ptr("base")},
		},
		{
			name:  "other empty template, base value set",
			base:  SystemPrompt{Template: testutils.Ptr("base")},
			other: &SystemPrompt{Template: testutils.Ptr("")},
			want:  SystemPrompt{Template: testutils.Ptr("")},
		},
		{
			name:  "base nil template, other set",
			base:  SystemPrompt{},
			other: &SystemPrompt{Template: testutils.Ptr("other")},
			want:  SystemPrompt{Template: testutils.Ptr("other")},
		},
		{
			name:  "base empty template, other nil",
			base:  SystemPrompt{Template: testutils.Ptr("")},
			other: nil,
			want:  SystemPrompt{Template: testutils.Ptr("")},
		},
		{
			name:  "base empty template, other set",
			base:  SystemPrompt{Template: testutils.Ptr("")},
			other: &SystemPrompt{Template: testutils.Ptr("other")},
			want:  SystemPrompt{Template: testutils.Ptr("other")},
		},
		{
			name:  "other set, base value set",
			base:  SystemPrompt{Template: testutils.Ptr("base")},
			other: &SystemPrompt{Template: testutils.Ptr("other")},
			want:  SystemPrompt{Template: testutils.Ptr("other")},
		},
		{
			name:  "EnableFor: other nil, base value set",
			base:  SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			other: nil,
			want:  SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
		},
		{
			name:  "EnableFor: other nil field, base value set",
			base:  SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			other: &SystemPrompt{},
			want:  SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
		},
		{
			name:  "EnableFor: base nil field, other set",
			base:  SystemPrompt{},
			other: &SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
			want:  SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
		},
		{
			name:  "EnableFor: other overrides base",
			base:  SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			other: &SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
			want:  SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
		},
		{
			name: "both Template and EnableFor merge",
			base: SystemPrompt{
				Template:  testutils.Ptr("base template"),
				EnableFor: testutils.Ptr(EnableForAll),
			},
			other: &SystemPrompt{
				Template: testutils.Ptr("other template"),
			},
			want: SystemPrompt{
				Template:  testutils.Ptr("other template"),
				EnableFor: testutils.Ptr(EnableForAll),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.base.MergeWith(tt.other))
		})
	}
}

func TestJudgePrompt_MergeWith(t *testing.T) {
	tests := []struct {
		name     string
		base     JudgePrompt
		other    JudgePrompt
		expected JudgePrompt
	}{
		{
			name:     "both empty",
			base:     JudgePrompt{},
			other:    JudgePrompt{},
			expected: JudgePrompt{},
		},
		{
			name: "base has values, other empty",
			base: JudgePrompt{
				Template:        testutils.Ptr("base template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("base format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("base expected")),
			},
			other: JudgePrompt{},
			expected: JudgePrompt{
				Template:        testutils.Ptr("base template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("base format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("base expected")),
			},
		},
		{
			name: "other overrides base",
			base: JudgePrompt{
				Template:        testutils.Ptr("base template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("base format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("base expected")),
			},
			other: JudgePrompt{
				Template:        testutils.Ptr("other template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("other format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("other expected")),
			},
			expected: JudgePrompt{
				Template:        testutils.Ptr("other template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("other format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("other expected")),
			},
		},
		{
			name: "partial override",
			base: JudgePrompt{
				Template:        testutils.Ptr("base template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("base format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("base expected")),
			},
			other: JudgePrompt{
				VerdictFormat: testutils.Ptr(NewResponseFormat("other format")),
			},
			expected: JudgePrompt{
				Template:        testutils.Ptr("base template"),
				VerdictFormat:   testutils.Ptr(NewResponseFormat("other format")),
				PassingVerdicts: testutils.Ptr(utils.NewValueSet("base expected")),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.base.MergeWith(tt.other)
			assert.Equal(t, tt.expected.Template, result.Template)
			assert.Equal(t, tt.expected.VerdictFormat, result.VerdictFormat)
			assert.Equal(t, tt.expected.PassingVerdicts, result.PassingVerdicts)
		})
	}
}

func TestToolSelector_MergeWith(t *testing.T) {
	tests := []struct {
		name     string
		base     ToolSelector
		other    *ToolSelector
		expected ToolSelector
	}{
		{
			name:     "both nil/empty",
			base:     ToolSelector{},
			other:    nil,
			expected: ToolSelector{},
		},
		{
			name: "base has values, other nil",
			base: ToolSelector{
				Disabled: testutils.Ptr(false),
				Tools: []ToolSelection{
					{
						Name:     "tool1",
						Disabled: testutils.Ptr(false),
						MaxCalls: testutils.Ptr(10),
					},
				},
			},
			other: nil,
			expected: ToolSelector{
				Disabled: testutils.Ptr(false),
				Tools: []ToolSelection{
					{
						Name:     "tool1",
						Disabled: testutils.Ptr(false),
						MaxCalls: testutils.Ptr(10),
					},
				},
			},
		},
		{
			name: "other overrides base disabled",
			base: ToolSelector{
				Disabled: testutils.Ptr(false),
			},
			other: &ToolSelector{
				Disabled: testutils.Ptr(true),
			},
			expected: ToolSelector{
				Disabled: testutils.Ptr(true),
			},
		},
		{
			name: "merge tools - other's tools override same names",
			base: ToolSelector{
				Tools: []ToolSelection{
					{
						Name:     "tool1",
						MaxCalls: testutils.Ptr(5),
					},
					{
						Name:     "tool2",
						Disabled: testutils.Ptr(true),
					},
				},
			},
			other: &ToolSelector{
				Tools: []ToolSelection{
					{
						Name:     "tool1",
						MaxCalls: testutils.Ptr(10),
					},
					{
						Name:    "tool3",
						Timeout: testutils.Ptr(30 * time.Second),
					},
				},
			},
			expected: ToolSelector{
				Tools: []ToolSelection{
					{
						Name:     "tool1",
						MaxCalls: testutils.Ptr(10),
					},
					{
						Name:     "tool2",
						Disabled: testutils.Ptr(true),
					},
					{
						Name:    "tool3",
						Timeout: testutils.Ptr(30 * time.Second),
					},
				},
			},
		},
		{
			name: "merge tools - partial override of tool properties",
			base: ToolSelector{
				Tools: []ToolSelection{
					{
						Name:        "tool1",
						Disabled:    testutils.Ptr(false),
						MaxCalls:    testutils.Ptr(5),
						Timeout:     testutils.Ptr(10 * time.Second),
						MaxMemoryMB: testutils.Ptr(256),
					},
				},
			},
			other: &ToolSelector{
				Tools: []ToolSelection{
					{
						Name:       "tool1",
						MaxCalls:   testutils.Ptr(15),
						CpuPercent: testutils.Ptr(50),
					},
				},
			},
			expected: ToolSelector{
				Tools: []ToolSelection{
					{
						Name:        "tool1",
						Disabled:    testutils.Ptr(false),
						MaxCalls:    testutils.Ptr(15),
						Timeout:     testutils.Ptr(10 * time.Second),
						MaxMemoryMB: testutils.Ptr(256),
						CpuPercent:  testutils.Ptr(50),
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.base.MergeWith(tt.other)

			assert.Equal(t, tt.expected.Disabled, result.Disabled)
			assertToolSelectionsMatch(t, tt.expected.Tools, result.Tools)
		})
	}
}

func TestTask_ResolveValidationRules(t *testing.T) {
	tests := []struct {
		name         string
		task         Task
		defaultRules ValidationRules
		wantRules    ValidationRules
		wantErr      bool
	}{
		{
			name: "resolve with default rules",
			task: Task{
				ValidationRules: &ValidationRules{
					CaseSensitive: testutils.Ptr(true),
				},
			},
			defaultRules: ValidationRules{
				IgnoreWhitespace: testutils.Ptr(true),
			},
			wantRules: ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(true),
			},
			wantErr: false,
		},
		{
			name: "resolve with judge prompt",
			task: Task{
				ValidationRules: &ValidationRules{
					Judge: JudgeSelector{
						Enabled: testutils.Ptr(true),
						Name:    testutils.Ptr("test-judge"),
						Prompt: JudgePrompt{
							Template: testutils.Ptr("custom judge prompt"),
						},
					},
				},
			},
			defaultRules: ValidationRules{},
			wantRules: ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Name:    testutils.Ptr("test-judge"),
					Prompt: JudgePrompt{
						Template: testutils.Ptr("custom judge prompt"),
					},
				},
			},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.task.ResolveValidationRules(tt.defaultRules)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				got := tt.task.GetResolvedValidationRules()
				assert.Equal(t, tt.wantRules.CaseSensitive, got.CaseSensitive)
				assert.Equal(t, tt.wantRules.IgnoreWhitespace, got.IgnoreWhitespace)
				assert.Equal(t, tt.wantRules.Judge.Enabled, got.Judge.Enabled)
				assert.Equal(t, tt.wantRules.Judge.Name, got.Judge.Name)
				assert.Equal(t, tt.wantRules.Judge.Variant, got.Judge.Variant)
				assert.Equal(t, tt.wantRules.Judge.Prompt.Template, got.Judge.Prompt.Template)
				assert.Equal(t, tt.wantRules.Judge.Prompt.VerdictFormat, got.Judge.Prompt.VerdictFormat)
				assert.Equal(t, tt.wantRules.Judge.Prompt.PassingVerdicts, got.Judge.Prompt.PassingVerdicts)
				if tt.wantRules.Judge.Prompt.Template != nil {
					// Verify the template can be resolved.
					data := struct{ Test string }{"test"}
					resolvedPrompt, err := got.Judge.Prompt.ResolveJudgePrompt(data)
					require.NoError(t, err)
					assert.Contains(t, resolvedPrompt, "custom judge prompt")
				}
			}
		})
	}
}

func TestTask_ResolveSystemPrompt(t *testing.T) {
	tests := []struct {
		name          string
		task          Task
		defaultConfig SystemPrompt
		wantPrompt    string
		wantErr       bool
	}{
		{
			name: "task has no system prompt, uses default",
			task: Task{
				ResponseResultFormat: NewResponseFormat("yaml"),
			},
			defaultConfig: SystemPrompt{Template: testutils.Ptr("Default: {{.ResponseResultFormat}}")},
			wantPrompt:    "Default: yaml",
			wantErr:       false,
		},
		{
			name: "task has template, default has template",
			task: Task{
				SystemPrompt:         &SystemPrompt{Template: testutils.Ptr("Task: {{.ResponseResultFormat}}")},
				ResponseResultFormat: NewResponseFormat("json"),
			},
			defaultConfig: SystemPrompt{Template: testutils.Ptr("Default template")},
			wantPrompt:    "Task: json",
			wantErr:       false,
		},
		{
			name: "invalid template syntax",
			task: Task{
				SystemPrompt:         &SystemPrompt{Template: testutils.Ptr("Invalid {{.MissingBrace")},
				ResponseResultFormat: NewResponseFormat("yaml"),
			},
			defaultConfig: SystemPrompt{Template: testutils.Ptr("Default")},
			wantPrompt:    "",
			wantErr:       true,
		},
		{
			name: "unknown template variable",
			task: Task{
				SystemPrompt:         &SystemPrompt{Template: testutils.Ptr("Variable {{.UnknownVariable}}")},
				ResponseResultFormat: NewResponseFormat("xml"),
			},
			defaultConfig: SystemPrompt{Template: testutils.Ptr("Default")},
			wantPrompt:    "",
			wantErr:       true,
		},
		{
			name: "EnableForText with schema format disables template resolution",
			task: Task{
				SystemPrompt: &SystemPrompt{Template: testutils.Ptr("Template: {{.ResponseResultFormat}}")},
				ResponseResultFormat: NewResponseFormat(map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"answer": map[string]interface{}{"type": "string"},
					},
				}),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForText)},
			wantPrompt:    "",
			wantErr:       false,
		},
		{
			name: "EnableForAll with schema format enables template resolution",
			task: Task{
				SystemPrompt: &SystemPrompt{Template: testutils.Ptr("Template: {{.ResponseResultFormat}}")},
				ResponseResultFormat: NewResponseFormat(map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"answer": map[string]interface{}{"type": "string"},
					},
				}),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			wantPrompt:    "Template: {\n  \"properties\": {\n    \"answer\": {\n      \"type\": \"string\"\n    }\n  },\n  \"type\": \"object\"\n}",
			wantErr:       false,
		},
		{
			name: "EnableForText with string format and no template creates default instruction",
			task: Task{
				ResponseResultFormat: NewResponseFormat("yes/no"),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForText)},
			wantPrompt:    "Provide the final answer in exactly this format: yes/no",
			wantErr:       false,
		},
		{
			name: "EnableForAll with string format and no template creates default instruction",
			task: Task{
				ResponseResultFormat: NewResponseFormat("yes/no"),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			wantPrompt:    "Provide the final answer in exactly this format: yes/no",
			wantErr:       false,
		},
		{
			name: "EnableForAll with schema format and no template produces empty prompt",
			task: Task{
				ResponseResultFormat: NewResponseFormat(map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"answer": map[string]interface{}{"type": "string"},
					},
				}),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			wantPrompt:    "",
			wantErr:       false,
		},
		{
			name: "EnableForNone with string format and no template produces empty prompt",
			task: Task{
				ResponseResultFormat: NewResponseFormat("yes/no"),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
			wantPrompt:    "",
			wantErr:       false,
		},
		{
			name: "EnableForNone with schema format and no template produces empty prompt",
			task: Task{
				ResponseResultFormat: NewResponseFormat(map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"answer": map[string]interface{}{"type": "string"},
					},
				}),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
			wantPrompt:    "",
			wantErr:       false,
		},
		{
			name: "default EnableFor (text) with string format and no template creates default instruction",
			task: Task{
				ResponseResultFormat: NewResponseFormat("yes/no"),
			},
			defaultConfig: SystemPrompt{}, // No EnableFor set, defaults to EnableForText
			wantPrompt:    "Provide the final answer in exactly this format: yes/no",
			wantErr:       false,
		},
		{
			name: "default EnableFor (text) with schema format and no template produces empty prompt",
			task: Task{
				ResponseResultFormat: NewResponseFormat(map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"answer": map[string]interface{}{"type": "string"},
					},
				}),
			},
			defaultConfig: SystemPrompt{}, // No EnableFor set, defaults to EnableForText
			wantPrompt:    "",
			wantErr:       false,
		},
		{
			name: "EnableForText with string format and custom template resolves template",
			task: Task{
				SystemPrompt:         &SystemPrompt{Template: testutils.Ptr("Custom: {{.ResponseResultFormat}}")},
				ResponseResultFormat: NewResponseFormat("answer"),
			},
			defaultConfig: SystemPrompt{EnableFor: testutils.Ptr(EnableForText)},
			wantPrompt:    "Custom: answer",
			wantErr:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok := tt.task.GetResolvedSystemPrompt()
			require.False(t, ok)

			err := tt.task.ResolveSystemPrompt(tt.defaultConfig)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				resolvedPrompt, ok := tt.task.GetResolvedSystemPrompt()
				if tt.wantPrompt == "" {
					assert.False(t, ok)
				} else {
					assert.True(t, ok)
					assert.Equal(t, tt.wantPrompt, resolvedPrompt)
				}
			}
		})
	}
}

func TestTask_ResolveMaxTurns(t *testing.T) {
	tests := []struct {
		name         string
		task         Task
		defaultValue int
		want         int
	}{
		{
			name:         "uses default when task override is nil",
			task:         Task{},
			defaultValue: 100,
			want:         100,
		},
		{
			name:         "task override takes precedence",
			task:         Task{MaxTurns: testutils.Ptr(50)},
			defaultValue: 100,
			want:         50,
		},
		{
			name:         "task override with zero disables limit",
			task:         Task{MaxTurns: testutils.Ptr(0)},
			defaultValue: 100,
			want:         0,
		},
		{
			name:         "default zero means unlimited",
			task:         Task{},
			defaultValue: 0,
			want:         0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, 0, tt.task.GetResolvedMaxTurns())

			tt.task.ResolveMaxTurns(tt.defaultValue)

			assert.Equal(t, tt.want, tt.task.GetResolvedMaxTurns())
		})
	}
}

func TestSystemPrompt_GetEnableFor(t *testing.T) {
	tests := []struct {
		name         string
		systemPrompt SystemPrompt
		want         SystemPromptEnabledFor
	}{
		{
			name:         "nil EnableFor defaults to text",
			systemPrompt: SystemPrompt{},
			want:         EnableForText,
		},
		{
			name:         "explicit EnableForAll",
			systemPrompt: SystemPrompt{EnableFor: testutils.Ptr(EnableForAll)},
			want:         EnableForAll,
		},
		{
			name:         "explicit EnableForText",
			systemPrompt: SystemPrompt{EnableFor: testutils.Ptr(EnableForText)},
			want:         EnableForText,
		},
		{
			name:         "explicit EnableForNone",
			systemPrompt: SystemPrompt{EnableFor: testutils.Ptr(EnableForNone)},
			want:         EnableForNone,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.systemPrompt.GetEnableFor()
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSystemPrompt_GetTemplate(t *testing.T) {
	tests := []struct {
		name         string
		systemPrompt SystemPrompt
		want         string
		wantOk       bool
	}{
		{
			name:         "nil template",
			systemPrompt: SystemPrompt{},
			want:         "",
			wantOk:       false,
		},
		{
			name:         "empty template",
			systemPrompt: SystemPrompt{Template: testutils.Ptr("")},
			want:         "",
			wantOk:       false,
		},
		{
			name:         "whitespace only template",
			systemPrompt: SystemPrompt{Template: testutils.Ptr("   ")},
			want:         "",
			wantOk:       false,
		},
		{
			name:         "valid template",
			systemPrompt: SystemPrompt{Template: testutils.Ptr("You are a helpful assistant")},
			want:         "You are a helpful assistant",
			wantOk:       true,
		},
		{
			name:         "template with whitespace",
			systemPrompt: SystemPrompt{Template: testutils.Ptr("  You are a helpful assistant  ")},
			want:         "  You are a helpful assistant  ",
			wantOk:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.systemPrompt.GetTemplate()
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantOk, ok)
		})
	}
}

func TestResponseFormat(t *testing.T) {
	t.Run("string format", func(t *testing.T) {
		var format ResponseFormat
		format.raw = "Provide answer as: YES or NO"

		stringValue, isString := format.AsString()
		_, isSchema := format.AsSchema()
		assert.True(t, isString)
		assert.False(t, isSchema)
		assert.Equal(t, "Provide answer as: YES or NO", stringValue)
	})

	t.Run("schema format", func(t *testing.T) {
		var format ResponseFormat
		format.raw = map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"answer": map[string]interface{}{
					"type": "string",
					"enum": []interface{}{"YES", "NO"},
				},
			},
			"required": []interface{}{"answer"},
		}

		_, isString := format.AsString()
		schemaValue, isSchema := format.AsSchema()
		assert.False(t, isString)
		assert.True(t, isSchema)
		assert.NotNil(t, schemaValue)
	})
}

func TestResponseFormat_String(t *testing.T) {
	t.Run("string format returns instruction as-is", func(t *testing.T) {
		format := NewResponseFormat("Provide answer as: YES or NO")
		assert.Equal(t, "Provide answer as: YES or NO", format.String())
	})

	t.Run("schema format returns pretty-printed JSON", func(t *testing.T) {
		format := NewResponseFormat(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"answer": map[string]interface{}{"type": "string"},
			},
			"required": []interface{}{"answer"},
		})
		got := format.String()
		assert.Contains(t, got, "\"type\": \"object\"")
		assert.Contains(t, got, "\"answer\"")
	})
}

func TestExplicitSchema(t *testing.T) {
	tests := []struct {
		name       string
		passing    utils.ValueSet
		wantSchema map[string]interface{}
		wantOk     bool
	}{
		{
			name:    "single object with $schema field is an explicit schema",
			passing: utils.NewValueSet(map[string]interface{}{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object"}),
			wantSchema: map[string]interface{}{
				"$schema": "https://json-schema.org/draft/2020-12/schema",
				"type":    "object",
			},
			wantOk: true,
		},
		{
			name:    "single object without $schema field is a literal value",
			passing: utils.NewValueSet(map[string]interface{}{"correct": true}),
			wantOk:  false,
		},
		{
			name:    "blank $schema field is a literal value",
			passing: utils.NewValueSet(map[string]interface{}{"$schema": "   ", "type": "object"}),
			wantOk:  false,
		},
		{
			name:    "multiple values is never an explicit schema",
			passing: utils.NewValueSet("Yes", "Y"),
			wantOk:  false,
		},
		{
			name:    "single string value is a literal value",
			passing: utils.NewValueSet("Yes"),
			wantOk:  false,
		},
		{
			name: "multiple object values is never an explicit schema",
			passing: utils.NewValueSet(
				map[string]interface{}{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object"},
				map[string]interface{}{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "string"},
			),
			wantOk: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			schema, ok := ExplicitSchema(tt.passing)
			assert.Equal(t, tt.wantOk, ok)
			if tt.wantOk {
				assert.Equal(t, tt.wantSchema, schema)
			}
		})
	}
}

func TestValueSet(t *testing.T) {
	t.Run("string values", func(t *testing.T) {
		expected := utils.NewValueSet("YES", "NO")

		stringSet, ok := expected.AsStringSet()
		assert.True(t, ok)
		assert.Len(t, stringSet.Values(), 2)
		assert.Contains(t, stringSet.Values(), "YES")
		assert.Contains(t, stringSet.Values(), "NO")
		assert.Equal(t, []interface{}{"YES", "NO"}, expected.Values())
	})

	t.Run("object values", func(t *testing.T) {
		expected := utils.NewValueSet(
			map[string]interface{}{"answer": "YES"},
			map[string]interface{}{"answer": "NO"},
		)

		stringSet, ok := expected.AsStringSet()
		assert.False(t, ok)
		assert.Empty(t, stringSet.Values()) // Should be empty since values are not strings
		assert.Len(t, expected.Values(), 2)
	})
}

func TestValidateTaskConfiguration(t *testing.T) {
	t.Run("valid string task", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4", "four"),
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("valid schema task", func(t *testing.T) {
		schema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"answer": map[string]interface{}{
					"type": "number",
				},
			},
			"required": []interface{}{"answer"},
		}

		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat(schema),
			ExpectedResult: utils.NewValueSet(
				map[string]interface{}{"answer": 4},
				map[string]interface{}{"answer": 4.0},
			),
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("invalid - string format with object expected results", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult: utils.NewValueSet(
				map[string]interface{}{"answer": 4},
			),
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "when response-result-format is plain text, all expected-result values must be plain text")
	})

	t.Run("invalid - schema with judge validation", func(t *testing.T) {
		schema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"answer": map[string]interface{}{
					"type": "number",
				},
			},
		}
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat(schema),
			ExpectedResult: utils.NewValueSet(
				map[string]interface{}{"answer": 4},
			),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "semantic validation cannot be used with structured schema-based response-result-format")
	})

	t.Run("invalid - expected result does not conform to schema", func(t *testing.T) {
		schema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"answer": map[string]interface{}{
					"type": "number",
				},
			},
			"required": []interface{}{"answer"},
		}
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat(schema),
			ExpectedResult: utils.NewValueSet(
				map[string]interface{}{"answer": "four"}, // string instead of number
			),
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected-result does not conform to response-result-format schema")
	})

	t.Run("invalid - malformed JSON schema", func(t *testing.T) {
		invalidSchema := map[string]interface{}{
			"type":       "object",
			"properties": "this_should_be_an_object_not_a_string", // Invalid: properties must be an object
			"required":   []interface{}{"answer"},
		}
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat(invalidSchema),
			ExpectedResult: utils.NewValueSet(
				map[string]interface{}{"answer": 4},
			),
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "response-result-format contains an invalid JSON schema")
	})

	t.Run("invalid - response format neither string nor schema", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat(123), // invalid type
			ExpectedResult:       utils.NewValueSet("4"),
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "response-result-format must be either plain text or a JSON schema object")
	})

	t.Run("invalid - judge prompt string response format with object expected result", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						Template:        testutils.Ptr("Is the response correct? Answer Yes or No."),
						VerdictFormat:   testutils.Ptr(NewResponseFormat("Yes or No")),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet(map[string]interface{}{"correct": true})), // object when string format
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "when judge verdict-format is plain text, all judge passing-verdicts values must be plain text")
	})

	t.Run("invalid - judge prompt schema response format with string expected result", func(t *testing.T) {
		judgeSchema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"correct": map[string]interface{}{
					"type": "boolean",
				},
			},
		}
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						Template:        testutils.Ptr("Evaluate the response using the schema."),
						VerdictFormat:   testutils.Ptr(NewResponseFormat(judgeSchema)),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet("yes")), // string when schema expects object
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "judge passing-verdicts does not conform to judge verdict-format schema")
	})

	t.Run("invalid - judge response format neither string nor schema", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						Template:        testutils.Ptr("Test template"),
						VerdictFormat:   testutils.Ptr(NewResponseFormat(123)), // invalid type
						PassingVerdicts: testutils.Ptr(utils.NewValueSet("yes")),
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "judge verdict-format must be either plain text or a JSON schema object")
	})

	t.Run("invalid - judge verdict-format specified without passing-verdicts", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						VerdictFormat: testutils.Ptr(NewResponseFormat("Yes or No")), // missing passing-verdicts half of the pair
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "judge verdict-format and passing-verdicts must either both be specified or both be left unset")
	})

	t.Run("invalid - judge passing-verdicts specified without verdict-format", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						PassingVerdicts: testutils.Ptr(utils.NewValueSet("correct")), // missing verdict-format half of the pair
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "judge verdict-format and passing-verdicts must either both be specified or both be left unset")
	})

	t.Run("invalid - judge passing-verdicts is empty", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						VerdictFormat:   testutils.Ptr(NewResponseFormat("Yes or No")),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet()), // no values accepted as passing
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "judge passing-verdicts must specify at least one value")
	})

	t.Run("valid - custom verdict-format/passing-verdicts pair without custom template", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						VerdictFormat:   testutils.Ptr(NewResponseFormat("Yes or No")),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet("Yes")),
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("valid - passing-verdicts explicit schema for score threshold", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						VerdictFormat: testutils.Ptr(NewResponseFormat(map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"score": map[string]interface{}{"type": "integer", "minimum": 0, "maximum": 100},
							},
							"required":             []interface{}{"score"},
							"additionalProperties": false,
						})),
						// An explicit JSON Schema (identified by "$schema") is a threshold
						// criterion matched directly against the raw verdict, not a literal
						// value expected to conform to verdict-format itself.
						PassingVerdicts: testutils.Ptr(utils.NewValueSet(map[string]interface{}{
							"$schema": "https://json-schema.org/draft/2020-12/schema",
							"type":    "object",
							"properties": map[string]interface{}{
								"score": map[string]interface{}{"type": "integer", "exclusiveMinimum": 80},
							},
							"required": []interface{}{"score"},
						})),
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("invalid - passing-verdicts explicit schema is malformed", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
					Prompt: JudgePrompt{
						VerdictFormat: testutils.Ptr(NewResponseFormat(map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"score": map[string]interface{}{"type": "integer"},
							},
						})),
						PassingVerdicts: testutils.Ptr(utils.NewValueSet(map[string]interface{}{
							"$schema":    "https://json-schema.org/draft/2020-12/schema",
							"properties": "this_should_be_an_object_not_a_string",
						})),
					},
				},
			},
		}

		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "judge passing-verdicts contains an invalid JSON schema")
	})

	t.Run("valid - schema-validation without $schema defaults to Draft 2020-12", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "Pick a number between 9.9 and 10.1",
			ResponseResultFormat: NewResponseFormat("a single number"),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"type":    "number",
				"minimum": 9.9,
				"maximum": 10.1,
			}),
			ValidationRules: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("valid - schema-validation with structured response-result-format", func(t *testing.T) {
		schema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"answer": map[string]interface{}{"type": "string"},
			},
			"required": []interface{}{"answer"},
		}
		task := Task{
			Name:                 "test",
			Prompt:               "Return JSON",
			ResponseResultFormat: NewResponseFormat(schema),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"answer": map[string]interface{}{"type": "string", "minLength": 1},
				},
				"required": []interface{}{"answer"},
			}),
			ValidationRules: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("valid - $schema literal without schema-validation flag is deep-match", func(t *testing.T) {
		task := Task{
			Name:   "test",
			Prompt: "What is 2+2?",
			ResponseResultFormat: NewResponseFormat(map[string]interface{}{
				"type": "object",
			}),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"$schema": "https://json-schema.org/draft/2020-12/schema",
				"type":    "number",
			}),
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("valid - schema-validation with normalization flags is allowed (ignored at runtime)", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "Pick a number",
			ResponseResultFormat: NewResponseFormat("number"),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"type":    "number",
				"minimum": 1,
			}),
			ValidationRules: &ValidationRules{
				CaseSensitive:    testutils.Ptr(true),
				IgnoreWhitespace: testutils.Ptr(true),
				TrimLines:        testutils.Ptr(true),
				SchemaValidation: testutils.Ptr(true),
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		assert.NoError(t, err)
	})

	t.Run("invalid - schema-validation and judge mutually exclusive same level", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"type": "number",
			}),
			ValidationRules: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
				},
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "schema-validation and judge validation are mutually exclusive")
	})

	t.Run("invalid - schema-validation and judge mutually exclusive via inheritance", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"type": "number",
			}),
			ValidationRules: &ValidationRules{
				Judge: JudgeSelector{
					Enabled: testutils.Ptr(true),
				},
			},
		}
		taskConfig := TaskConfig{
			Tasks: []Task{task},
			ValidationRules: ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "schema-validation and judge validation are mutually exclusive")
	})

	t.Run("invalid - schema-validation with scalar expected-result", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult:       utils.NewValueSet("4"),
			ValidationRules: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "when schema-validation is enabled, expected-result must contain exactly one JSON Schema object")
	})

	t.Run("invalid - schema-validation with multiple expected-result values", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult: utils.NewValueSet(
				map[string]interface{}{"type": "number"},
				map[string]interface{}{"type": "string"},
			),
			ValidationRules: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "when schema-validation is enabled, expected-result must contain exactly one JSON Schema object")
	})

	t.Run("invalid - schema-validation with malformed schema", func(t *testing.T) {
		task := Task{
			Name:                 "test",
			Prompt:               "What is 2+2?",
			ResponseResultFormat: NewResponseFormat("Number"),
			ExpectedResult: utils.NewValueSet(map[string]interface{}{
				"type":       "object",
				"properties": "this_should_be_an_object_not_a_string",
			}),
			ValidationRules: &ValidationRules{
				SchemaValidation: testutils.Ptr(true),
			},
		}
		taskConfig := TaskConfig{
			Tasks:           []Task{task},
			ValidationRules: ValidationRules{},
		}
		err := taskConfig.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected-result contains an invalid JSON schema")
	})
}

func TestJudgePrompt_Getters_DefaultsAndOverrides(t *testing.T) {
	t.Run("defaults when unset", func(t *testing.T) {
		var jp JudgePrompt
		gotFormat := jp.GetVerdictFormat()
		if schema, ok := gotFormat.AsSchema(); assert.True(t, ok, "default verdict format should be schema") {
			expectedDefaultSchema := map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"correct": map[string]interface{}{
						"type":        "boolean",
						"title":       "Semantic Equivalence Verdict",
						"description": "True if the candidate response is semantically equivalent to any expected answer, false otherwise. Follow the provided evaluation criteria and normalization rules.",
					},
				},
				"required":             []interface{}{"correct"},
				"additionalProperties": false,
			}
			assert.Equal(t, expectedDefaultSchema, schema)
		}

		gotPassing := jp.GetPassingVerdicts()
		expectedVerdicts := utils.NewValueSet(map[string]interface{}{"correct": true})
		assert.Equal(t, expectedVerdicts.Values(), gotPassing.Values())
	})

	t.Run("overrides when set", func(t *testing.T) {
		customSchema := map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"ok": map[string]interface{}{"type": "boolean"},
			},
			"required": []interface{}{"ok"},
		}
		customVerdicts := utils.NewValueSet(map[string]interface{}{"ok": true})
		jp := JudgePrompt{
			VerdictFormat:   testutils.Ptr(NewResponseFormat(customSchema)),
			PassingVerdicts: testutils.Ptr(customVerdicts),
		}

		gotFormat := jp.GetVerdictFormat()
		if schema, ok := gotFormat.AsSchema(); assert.True(t, ok, "override verdict format should be schema") {
			assert.Equal(t, customSchema, schema)
		}

		gotPassing := jp.GetPassingVerdicts()
		assert.Equal(t, customVerdicts.Values(), gotPassing.Values())
	})
}

func TestFileOptions_MergeWith(t *testing.T) {
	tests := []struct {
		name     string
		base     FileOptions
		other    *FileOptions
		expected FileOptions
	}{
		{
			name:     "nil other uses base",
			base:     FileOptions{ImageDetail: testutils.Ptr(ImageDetailHigh)},
			other:    nil,
			expected: FileOptions{ImageDetail: testutils.Ptr(ImageDetailHigh)},
		},
		{
			name:     "empty other uses base",
			base:     FileOptions{ImageDetail: testutils.Ptr(ImageDetailLow)},
			other:    &FileOptions{},
			expected: FileOptions{ImageDetail: testutils.Ptr(ImageDetailLow)},
		},
		{
			name:     "other overrides base",
			base:     FileOptions{ImageDetail: testutils.Ptr(ImageDetailLow)},
			other:    &FileOptions{ImageDetail: testutils.Ptr(ImageDetailOriginal)},
			expected: FileOptions{ImageDetail: testutils.Ptr(ImageDetailOriginal)},
		},
		{
			name:     "other sets when base is empty",
			base:     FileOptions{},
			other:    &FileOptions{ImageDetail: testutils.Ptr(ImageDetailMedium)},
			expected: FileOptions{ImageDetail: testutils.Ptr(ImageDetailMedium)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.base.MergeWith(tt.other)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestTaskFile_ResolveFileOptions(t *testing.T) {
	tests := []struct {
		name           string
		defaultOptions FileOptions
		fileOptions    *FileOptions
		expected       FileOptions
	}{
		{
			name:           "inherits from default",
			defaultOptions: FileOptions{ImageDetail: testutils.Ptr(ImageDetailHigh)},
			fileOptions:    nil,
			expected:       FileOptions{ImageDetail: testutils.Ptr(ImageDetailHigh)},
		},
		{
			name:           "file overrides default",
			defaultOptions: FileOptions{ImageDetail: testutils.Ptr(ImageDetailLow)},
			fileOptions:    &FileOptions{ImageDetail: testutils.Ptr(ImageDetailOriginal)},
			expected:       FileOptions{ImageDetail: testutils.Ptr(ImageDetailOriginal)},
		},
		{
			name:           "empty default and nil file options",
			defaultOptions: FileOptions{},
			fileOptions:    nil,
			expected:       FileOptions{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := TaskFile{Options: tt.fileOptions}
			file.ResolveFileOptions(tt.defaultOptions)
			assert.Equal(t, tt.expected, file.GetResolvedFileOptions())
		})
	}
}

func TestFileOptions_HasAccess(t *testing.T) {
	tests := []struct {
		name   string
		opts   FileOptions
		access FileAccess
		want   bool
	}{
		{name: "nil defaults to native", opts: FileOptions{}, access: FileAccessNative, want: true},
		{name: "nil defaults to local", opts: FileOptions{}, access: FileAccessLocal, want: true},
		{name: "explicit native only - native", opts: FileOptions{Access: []FileAccess{FileAccessNative}}, access: FileAccessNative, want: true},
		{name: "explicit native only - local", opts: FileOptions{Access: []FileAccess{FileAccessNative}}, access: FileAccessLocal, want: false},
		{name: "explicit local only - native", opts: FileOptions{Access: []FileAccess{FileAccessLocal}}, access: FileAccessNative, want: false},
		{name: "explicit local only - local", opts: FileOptions{Access: []FileAccess{FileAccessLocal}}, access: FileAccessLocal, want: true},
		{name: "both - native", opts: FileOptions{Access: []FileAccess{FileAccessNative, FileAccessLocal}}, access: FileAccessNative, want: true},
		{name: "both - local", opts: FileOptions{Access: []FileAccess{FileAccessNative, FileAccessLocal}}, access: FileAccessLocal, want: true},
		{name: "reverse order - native", opts: FileOptions{Access: []FileAccess{FileAccessLocal, FileAccessNative}}, access: FileAccessNative, want: true},
		{name: "reverse order - local", opts: FileOptions{Access: []FileAccess{FileAccessLocal, FileAccessNative}}, access: FileAccessLocal, want: true},
		{name: "explicit empty - native", opts: FileOptions{Access: []FileAccess{}}, access: FileAccessNative, want: false},
		{name: "explicit empty - local", opts: FileOptions{Access: []FileAccess{}}, access: FileAccessLocal, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.opts.HasAccess(tt.access))
		})
	}
}

func TestTaskFile_HasAccess(t *testing.T) {
	t.Run("unresolved options default to native and local", func(t *testing.T) {
		file := TaskFile{Name: "f"}
		assert.True(t, file.HasAccess(FileAccessNative))
		assert.True(t, file.HasAccess(FileAccessLocal))
	})
	t.Run("resolved options are honored", func(t *testing.T) {
		file := TaskFile{Name: "f", Options: &FileOptions{Access: []FileAccess{FileAccessLocal}}}
		file.ResolveFileOptions(FileOptions{Access: []FileAccess{FileAccessNative, FileAccessLocal}})
		assert.False(t, file.HasAccess(FileAccessNative))
		assert.True(t, file.HasAccess(FileAccessLocal))
	})
}

func TestFileOptions_MergeWith_Access(t *testing.T) {
	tests := []struct {
		name     string
		base     FileOptions
		other    *FileOptions
		expected FileOptions
	}{
		{
			name:     "nil other retains base access",
			base:     FileOptions{Access: []FileAccess{FileAccessNative}},
			other:    nil,
			expected: FileOptions{Access: []FileAccess{FileAccessNative}},
		},
		{
			name:     "empty other retains base access",
			base:     FileOptions{Access: []FileAccess{FileAccessNative, FileAccessLocal}},
			other:    &FileOptions{},
			expected: FileOptions{Access: []FileAccess{FileAccessNative, FileAccessLocal}},
		},
		{
			name:     "other replaces base entirely",
			base:     FileOptions{Access: []FileAccess{FileAccessNative, FileAccessLocal}},
			other:    &FileOptions{Access: []FileAccess{FileAccessNative}},
			expected: FileOptions{Access: []FileAccess{FileAccessNative}},
		},
		{
			name:     "other replaces with local only",
			base:     FileOptions{Access: []FileAccess{FileAccessNative}},
			other:    &FileOptions{Access: []FileAccess{FileAccessLocal}},
			expected: FileOptions{Access: []FileAccess{FileAccessLocal}},
		},
		{
			name:     "nil base with other sets",
			base:     FileOptions{},
			other:    &FileOptions{Access: []FileAccess{FileAccessLocal}},
			expected: FileOptions{Access: []FileAccess{FileAccessLocal}},
		},
		{
			name:     "does not alias override slice",
			base:     FileOptions{Access: []FileAccess{FileAccessNative}},
			other:    &FileOptions{Access: []FileAccess{FileAccessLocal}},
			expected: FileOptions{Access: []FileAccess{FileAccessLocal}},
		},
		{
			name:     "access and image-detail merged independently",
			base:     FileOptions{ImageDetail: testutils.Ptr(ImageDetailHigh), Access: []FileAccess{FileAccessNative, FileAccessLocal}},
			other:    &FileOptions{Access: []FileAccess{FileAccessNative}},
			expected: FileOptions{ImageDetail: testutils.Ptr(ImageDetailHigh), Access: []FileAccess{FileAccessNative}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.base.MergeWith(tt.other)
			assert.Equal(t, tt.expected, got)
			// Verify no aliasing: mutating other should not affect result.
			if tt.other != nil && tt.other.Access != nil && len(tt.other.Access) > 0 {
				original := got.Access[0]
				tt.other.Access[0] = "mutated"
				assert.Equal(t, original, got.Access[0])
				tt.other.Access[0] = original
			}
		})
	}
}

func TestTask_RequiresNativeFileInput(t *testing.T) {
	// Helper that directly sets resolved options for clarity.
	resolvedFile := func(access []FileAccess) TaskFile {
		var f TaskFile
		if access == nil {
			f.ResolveFileOptions(FileOptions{})
		} else {
			f.Options = &FileOptions{Access: access}
			f.ResolveFileOptions(FileOptions{})
		}
		return f
	}
	tests := []struct {
		name  string
		files []TaskFile
		want  bool
	}{
		{name: "no files", files: nil, want: false},
		{name: "omitted access defaults to native", files: []TaskFile{resolvedFile(nil)}, want: true},
		{name: "native only", files: []TaskFile{resolvedFile([]FileAccess{FileAccessNative})}, want: true},
		{name: "local only", files: []TaskFile{resolvedFile([]FileAccess{FileAccessLocal})}, want: false},
		{name: "native+local", files: []TaskFile{resolvedFile([]FileAccess{FileAccessNative, FileAccessLocal})}, want: true},
		{name: "mixed native and local", files: []TaskFile{resolvedFile([]FileAccess{FileAccessNative}), resolvedFile([]FileAccess{FileAccessLocal})}, want: true},
		{name: "multiple local only", files: []TaskFile{resolvedFile([]FileAccess{FileAccessLocal}), resolvedFile([]FileAccess{FileAccessLocal})}, want: false},
		{name: "mixed local and native+local", files: []TaskFile{resolvedFile([]FileAccess{FileAccessLocal}), resolvedFile([]FileAccess{FileAccessNative, FileAccessLocal})}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := Task{Files: tt.files}
			assert.Equal(t, tt.want, task.RequiresNativeFileInput())
		})
	}
}

func TestValidateTaskConfiguration_FileAccess(t *testing.T) {
	t.Run("valid omitted access", func(t *testing.T) {
		task := Task{Name: "test", Prompt: "p", ResponseResultFormat: NewResponseFormat("x"), ExpectedResult: utils.NewValueSet("y")}
		cfg := TaskConfig{Tasks: []Task{task}}
		assert.NoError(t, cfg.Validate())
	})
	t.Run("valid explicit native", func(t *testing.T) {
		task := Task{Name: "test", Prompt: "p", ResponseResultFormat: NewResponseFormat("x"), ExpectedResult: utils.NewValueSet("y"), Files: []TaskFile{{Name: "f", URI: URI{raw: "file.txt", parsed: mustParseURL("file.txt")}, Options: &FileOptions{Access: []FileAccess{FileAccessNative}}}}}
		cfg := TaskConfig{Tasks: []Task{task}}
		assert.NoError(t, cfg.Validate())
	})
	t.Run("valid explicit local", func(t *testing.T) {
		task := Task{Name: "test", Prompt: "p", ResponseResultFormat: NewResponseFormat("x"), ExpectedResult: utils.NewValueSet("y"), Files: []TaskFile{{Name: "f", URI: URI{raw: "file.txt", parsed: mustParseURL("file.txt")}, Options: &FileOptions{Access: []FileAccess{FileAccessLocal}}}}}
		cfg := TaskConfig{Tasks: []Task{task}}
		assert.NoError(t, cfg.Validate())
	})
	t.Run("invalid explicit empty file access", func(t *testing.T) {
		task := Task{Name: "test", Prompt: "p", ResponseResultFormat: NewResponseFormat("x"), ExpectedResult: utils.NewValueSet("y"), Files: []TaskFile{{Name: "f", URI: URI{raw: "file.txt", parsed: mustParseURL("file.txt")}, Options: &FileOptions{Access: []FileAccess{}}}}}
		cfg := TaskConfig{Tasks: []Task{task}}
		err := cfg.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access must not be empty")
	})
	t.Run("invalid explicit empty global access", func(t *testing.T) {
		task := Task{Name: "test", Prompt: "p", ResponseResultFormat: NewResponseFormat("x"), ExpectedResult: utils.NewValueSet("y")}
		cfg := TaskConfig{Tasks: []Task{task}, FileOptions: FileOptions{Access: []FileAccess{}}}
		err := cfg.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "file-options access must not be empty")
	})
	t.Run("invalid duplicate access via validator", func(t *testing.T) {
		// Direct validator check for duplicate values.
		opts := FileOptions{Access: []FileAccess{FileAccessNative, FileAccessNative}}
		err := validate.Struct(opts)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unique")
	})
	t.Run("invalid unknown access via validator", func(t *testing.T) {
		opts := FileOptions{Access: []FileAccess{"invalid"}}
		err := validate.Struct(opts)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "oneof")
	})
}

func mustParseURL(raw string) *url.URL {
	u, _ := url.Parse(raw)
	return u
}
