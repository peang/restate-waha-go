package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	restate "github.com/restatedev/sdk-go"
	"github.com/restatedev/sdk-go/server"
)

// Struct untuk payload request dari user
type WhatsAppRequest struct {
	Phone   string `json:"phone"`
	Message string `json:"message"`
}

// Struct untuk payload ke WAHA
type WahaPayload struct {
	ChatID  string `json:"chatId"`
	Text    string `json:"text"`
	Session string `json:"session"`
}

// normalizePhoneNumber mengubah nomor Indonesia ke format WAHA
// Input: 087770577101, 6287770577101, +6287770577101, 0877-7057-7101
// Output: 6287770577101@c.us
func normalizePhoneNumber(phone string) (string, error) {
	// Hapus semua karakter non-digit
	re := regexp.MustCompile(`[^\d]`)
	cleaned := re.ReplaceAllString(phone, "")

	// Validasi: harus ada angka
	if len(cleaned) == 0 {
		return "", fmt.Errorf("phone number is empty")
	}

	// Handle format Indonesia
	if strings.HasPrefix(cleaned, "0") {
		// 087770577101 -> 6287770577101
		cleaned = "62" + cleaned[1:]
	} else if strings.HasPrefix(cleaned, "62") {
		// Sudah format 62xxx, keep as is
	} else if len(cleaned) >= 10 {
		// Assume Indonesian number without prefix
		cleaned = "62" + cleaned
	} else {
		return "", fmt.Errorf("invalid phone number format: %s", phone)
	}

	// Validasi panjang (Indonesia: 10-13 digit setelah 62)
	if len(cleaned) < 11 || len(cleaned) > 15 {
		return "", fmt.Errorf("phone number length invalid: %s", cleaned)
	}

	// Format untuk WAHA: 6287770577101@c.us
	return cleaned + "@c.us", nil
}

// Service struct - handler akan menjadi method dari struct ini
type WhatsAppService struct{}

// ServiceName returns custom service name untuk endpoint
// Dengan ini, service akan tersedia di /whatsapp/Send bukan /WhatsAppService/Send
func (WhatsAppService) ServiceName() string {
	return "whatsapp"
}

// Handler untuk mengirim WhatsApp message
// Signature: (ctx restate.Context, req WhatsAppRequest) (string, error)
func (WhatsAppService) Send(ctx restate.Context, req WhatsAppRequest) (string, error) {
	log.Printf("[Restate] Menerima request untuk: %s", req.Phone)

	// === VALIDASI SYNCHRONOUS (Sebelum masuk Durable Step) ===
	// Validasi message tidak kosong
	if strings.TrimSpace(req.Message) == "" {
		log.Printf("[Validation Error] Message is empty")
		return "", restate.TerminalError(fmt.Errorf("message cannot be empty"))
	}

	// Normalize dan validasi phone number
	normalizedPhone, err := normalizePhoneNumber(req.Phone)
	if err != nil {
		log.Printf("[Validation Error] Invalid phone: %v", err)
		return "", restate.TerminalError(fmt.Errorf("invalid phone number: %v", err))
	}

	log.Printf("[Normalized] %s -> %s", req.Phone, normalizedPhone)

	// === DURABLE STEP ZONE (Async Processing ke WAHA) ===
	// Fungsi di dalam restate.Run ini dijamin "At-Least-Once" dengan retry otomatis.
	// Jika WAHA down, Restate akan me-retry blok ini.
	response, err := restate.Run(ctx, func(ctx restate.RunContext) (string, error) {
		log.Println("[Attempt] Mencoba mengirim ke WAHA...")

		// 1. Siapkan Payload ke WAHA dengan nomor yang sudah dinormalisasi
		wahaPayload := WahaPayload{
			ChatID:  normalizedPhone, // Gunakan nomor yang sudah dinormalisasi
			Text:    req.Message,
			Session: "default",
		}
		jsonData, _ := json.Marshal(wahaPayload)

		// Load configuration
		cfg := LoadConfig()
		cfg.LogConfig()

		// 2. Tentukan URL WAHA (Ambil dari config)
		wahaURL := cfg.WahaAPIURL

		// 3. Ambil API Key dari config
		wahaAPIKey := cfg.WahaAPIKey

		// 4. Lakukan HTTP Request dengan API Key
		req, err := http.NewRequest("POST", wahaURL, bytes.NewBuffer(jsonData))
		if err != nil {
			log.Printf("[Fail] Failed to create request: %v", err)
			return "", err
		}

		// Set headers
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", wahaAPIKey)

		client := &http.Client{}
		resp, err := client.Do(req)

		// HANDLE ERROR NETWORK (Koneksi putus / WAHA mati)
		if err != nil {
			log.Printf("[Fail] Network Error: %v. Memicu Retry...", err)
			// Return error biasa akan memicu Automatic Retry dari Restate
			return "", err
		}
		defer resp.Body.Close()

		// HANDLE SUCCESS
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			log.Println("[Success] Pesan terkirim ke WAHA")
			return "Sent Successfully", nil
		}

		// HANDLE 422 - Check if it's temporary or permanent
		if resp.StatusCode == 422 {
			// Read response body to determine error type
			body, _ := io.ReadAll(resp.Body)
			bodyStr := string(body)

			log.Printf("[422 Error] WAHA returned 422: %s", bodyStr)

			// Check for temporary session-related errors that should be retried
			bodyLower := strings.ToLower(bodyStr)
			if strings.Contains(bodyLower, "session") ||
				strings.Contains(bodyLower, "not authenticated") ||
				strings.Contains(bodyLower, "not ready") ||
				strings.Contains(bodyLower, "unauthorized") ||
				strings.Contains(bodyLower, "whatsapp") && strings.Contains(bodyLower, "not") {
				log.Printf("[Temporary 422] Session not ready: %s. Will retry...", bodyStr)
				return "", fmt.Errorf("WAHA session not ready: %s", bodyStr)
			}

			// Check for permanent validation errors (phone format, etc.)
			if strings.Contains(bodyLower, "phone") ||
				strings.Contains(bodyLower, "chatid") ||
				strings.Contains(bodyLower, "invalid") && (strings.Contains(bodyLower, "format") || strings.Contains(bodyLower, "number")) {
				log.Printf("[Terminal Error] Validation Error: %d - %s", resp.StatusCode, bodyStr)
				return "", restate.TerminalError(fmt.Errorf("invalid request to WAHA: %s", bodyStr))
			}

			// For other 422 errors, default to retrying (safer approach)
			log.Printf("[Retry 422] Unknown 422 error, treating as temporary: %s", bodyStr)
			return "", fmt.Errorf("WAHA temporary error: %s", bodyStr)
		}

		// HANDLE SEMUA ERROR LAINNYA - RETRY TERUS
		// Termasuk 404 (service not ready), 5xx (server error), dll
		log.Printf("[Retry] WAHA returned error: %d. Will retry...", resp.StatusCode)
		return "", fmt.Errorf("WAHA error: status %d", resp.StatusCode)
	},
		// Konfigurasi retry policy - INFINITE RETRY sampai WAHA hidup
		// Tidak ada MaxRetryDuration, jadi akan retry selamanya
		restate.WithInitialRetryInterval(time.Second*1), // Mulai dengan 1 detik
		restate.WithRetryIntervalFactor(2.0),            // Exponential backoff 2x
		restate.WithMaxRetryInterval(time.Second*30),    // Max 30 detik antar retry
		restate.WithName("send_whatsapp_message"),       // Nama untuk observability
	)

	if err != nil {
		return "", err
	}

	return response, nil
}

func main() {
	// 1. Buat Server Restate dan Bind Service dengan reflection
	// ServiceName() method akan membuat endpoint: /whatsapp/Send
	srv := server.NewRestate().
		Bind(restate.Reflect(WhatsAppService{}))

	// 2. Jalankan Server di port 9080
	log.Println("🚀 Restate Go Service listening on port 9080...")
	log.Println("📱 WhatsApp service available at: /whatsapp/Send")

	if err := srv.Start(context.Background(), ":9080"); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
