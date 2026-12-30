package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

const ledgerCSV = "item,qty\npen,4\nbook,7\n"

type mockResource struct {
	contentType string
	body        []byte
}

// The private chat sends an image, a file, and the question as three receive
// events. What reaches the executor must be the pair, never a partial order.
func TestFeishuCSVAndPicture(t *testing.T) {
	for _, tc := range []struct {
		mime  string
		data  []byte
		valid bool
	}{
		{"text/csv; charset=UTF-8", []byte(ledgerCSV), true},
		{"application/vnd.ms-excel", []byte(ledgerCSV), true},
		{"application/octet-stream", []byte(ledgerCSV), true},
		{"text/csv", []byte{'x', 0, 'y'}, false},
		{"application/octet-stream", []byte{0xff, 0xfb, 0x00}, false},
		{"application/json", []byte(`{"code":123}`), false},
	} {
		want := "accept"
		if !tc.valid {
			want = "reject"
		}
		t.Run(want+" "+tc.mime, func(t *testing.T) {
			h, mac, mock, conn := album(t, 10*time.Second)
			png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aXXsAAAAASUVORK5CYII=")
			if err != nil {
				t.Fatal(err)
			}
			mock.mu.Lock()
			mock.resources = map[string]mockResource{
				"/open-apis/im/v1/messages/om_photo/resources/img_om_photo": {"image/png", png},
				"/open-apis/im/v1/messages/om_file/resources/file_data":     {tc.mime, tc.data},
			}
			mock.mu.Unlock()
			h.StartOutboxWorker(t.Context())
			t.Cleanup(h.StopOutboxWorker)
			conn.shows(t, "om_photo")
			conn.send(t, "om_file", "", "file", map[string]any{"file_key": "file_data", "file_name": "ledger.csv", "file_size": len(tc.data)})
			conn.says(t, "om_check", "请一起核对图片和清单")
			waitForCondition(t, 6*time.Second, func() bool {
				return mac.count(protocol.MethodDispatchCommand) > 0 || strings.Contains(mock.under("om_check")+mock.under("om_file"), "没读到")
			}, "dispatch or specific attachment error")
			if !tc.valid {
				if n := mac.count(protocol.MethodDispatchCommand); n != 0 {
					t.Fatal("错报为 CSV 的数据仍被派发", n)
				}
				return
			}
			if mac.count(protocol.MethodDispatchCommand) != 1 {
				t.Fatalf("两份没有送达：%s", mock.under("om_check"))
			}
			cmd := mac.dispatched(1)
			if len(cmd.Attachments) != 2 || cmd.Attachments[0].ContentType != "image/png" || cmd.Attachments[1].ContentType != "text/csv" || cmd.Attachments[1].Name != "ledger.csv" || cmd.Attachments[1].SizeBytes != 22 {
				t.Fatalf("unexpected references: %+v", cmd.Attachments)
			}
			for i, ref := range cmd.Attachments {
				meta, file, err := h.assets.Open(t.Context(), ref.ID, domain.VisibilityPrivate)
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(file)
				_ = file.Close()
				if err != nil || meta.VisibilityRank != domain.VisibilityPrivate || !bytes.Equal(got, [][]byte{png, tc.data}[i]) {
					t.Fatal("lost or changed attachment", i)
				}
			}
			mac.answers(cmd, "已核对两份附件")
		})
	}
}

func TestCSVUploadChecksTheBodyAndMediaType(t *testing.T) {
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 4<<20)
	for _, tc := range []struct {
		name, mime, data string
		code             int
	}{
		{"ledger.csv", "text/csv", ledgerCSV, 201},
		{"清单.CSV", "TEXT/CSV; charset=utf-8", "\ufeff标题,备注\r\n书,\"一行,第二行\n新行\"\r\n", 201},
		{"list.csv", "text/plain; charset=utf-8", ledgerCSV, 201},
		{"list.csv", "application/octet-stream", ledgerCSV, 201},
		{"list.csv", "binary/octet-stream", ledgerCSV, 201},
		{"list.csv", "application/octet-stream; charset=binary", ledgerCSV, 201},
		{"", "text/csv", ledgerCSV, 201},
		{"list.csv", "application/vnd.ms-excel", ledgerCSV, 201},
		{"list.csv", "application/csv", ledgerCSV, 201},
		{"table", "text/csv", ledgerCSV, 201},
		{"table.csv", "text/csv; charset=gbk", ledgerCSV, 400},
		{"table.csv", "image/png", ledgerCSV, 400},
		{"table.csv", "text/html", "<!DOCTYPE html><html>", 400},
		{"table.csv", "text/csv", "%PDF-1.4\n", 400},
		{"table.csv", "application/octet-stream", "A,B\n\xff,3", 400},
		{"table.csv", "text/csv", strings.Repeat("pen,4\n", 800) + "book,\x00", 400},
		{"bad.csv", "text/csv; charset", ledgerCSV, 400},
		{"not-image.png", "text/csv", ledgerCSV, 400},
		{"table.csv", "text/csv", "title,qty\nname,\x00", 400},
		{"table.csv", "text/plain", ledgerCSV + "\x01,2", 400},
		{"table.csv", "text/csv", "name,count\n\"unterminated,1", 400},
		{"table.csv", "text/csv", "name,count\n1,2,3", 400},
		{"table.csv", "text/csv", "\ufeff", 400},
		{"many.csv", "text/csv", strings.Repeat("abc,12\n", 320000), 201},
		{"long.csv", "text/csv", strings.Repeat("a", 1<<20) + ",x", 413},
		{"max.csv", "text/csv", strings.Repeat("1,2\n", 1<<20) + "x", 413},
	} {
		t.Run(tc.name+" "+tc.mime, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/assets", strings.NewReader(tc.data))
			req.Header.Set("Content-Type", tc.mime)
			req.Header.Set("X-Alex-Asset-Name", tc.name)
			rec := httptest.NewRecorder()
			h.assets.HandleUpload(rec, req)
			if rec.Code != tc.code {
				t.Fatalf("status=%d expected=%d response=%s", rec.Code, tc.code, rec.Body)
			}
			if tc.code != 201 {
				return
			}
			var asset domain.Asset
			if json.Unmarshal(rec.Body.Bytes(), &asset) != nil || asset.ContentType != "text/csv" || asset.SizeBytes != int64(len(tc.data)) {
				t.Fatalf("wrong metadata: %s", rec.Body)
			}
			rec = httptest.NewRecorder()
			h.assets.HandleDownload(rec, httptest.NewRequest(http.MethodGet, "/api/v1/assets/"+asset.ID+"?inline=1", nil), domain.VisibilityPrivate)
			if rec.Code != 200 || rec.Body.String() != tc.data || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("download changed the content or opened inline")
			}
		})
	}
}
