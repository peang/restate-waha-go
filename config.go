package main

import (
	"log"
	"os"
	"strconv"
)

// Config holds all configuration for the WhatsApp service
type Config struct {
	// WAHA Configuration
	WahaAPIURL string
	WahaAPIKey string

	// Service Configuration
	ServicePort string
	ServiceName string

	// Logging
	LogLevel string
	Debug    bool
}

// LoadConfig loads configuration from environment variables
func LoadConfig() *Config {
	return &Config{
		// WAHA Configuration
		WahaAPIURL: getEnv("WAHA_API_URL", "http://waha.localhost/api/sendText"),
		WahaAPIKey: getEnv("WAHA_API_KEY", "waha_api_key"),

		// Service Configuration
		ServicePort: getEnv("SERVICE_PORT", "9080"),
		ServiceName: getEnv("SERVICE_NAME", "whatsapp"),

		// Logging
		LogLevel: getEnv("LOG_LEVEL", "info"),
		Debug:    getEnvAsBool("DEBUG", false),
	}
}

// getEnv gets an environment variable or returns a default value
func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}

// getEnvAsBool gets an environment variable as boolean
func getEnvAsBool(key string, defaultValue bool) bool {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	boolValue, err := strconv.ParseBool(value)
	if err != nil {
		log.Printf("Warning: Invalid boolean value for %s, using default: %v", key, defaultValue)
		return defaultValue
	}
	return boolValue
}

// LogConfig logs the current configuration (without sensitive data)
func (c *Config) LogConfig() {
	log.Println("=== Service Configuration ===")
	log.Printf("Service Name: %s", c.ServiceName)
	log.Printf("Service Port: %s", c.ServicePort)
	log.Printf("WAHA API URL: %s", c.WahaAPIURL)
	log.Printf("WAHA API Key: %s", maskString(c.WahaAPIKey))
	log.Printf("Log Level: %s", c.LogLevel)
	log.Printf("Debug Mode: %v", c.Debug)
	log.Println("============================")
}

// maskString masks sensitive strings for logging
func maskString(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return s[:4] + "****"
}
