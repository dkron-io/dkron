package http

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	types "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigSchemaIncludesTLSOptions(t *testing.T) {
	schema, err := (&HTTP{}).ConfigSchema()
	assert.NoError(t, err)

	var decoded struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	assert.NoError(t, json.Unmarshal([]byte(schema), &decoded))
	for _, key := range []string{
		"tlsNoVerifyPeer",
		"tlsRootCAsFile",
		"tlsCertificateFile",
		"tlsCertificateKeyFile",
	} {
		assert.Contains(t, decoded.Properties, key)
	}
}

func newTestServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("Path: %s", r.URL.Path)
		switch r.URL.Path {

		// Handlers to control known HTTP response codes
		case "/200":
			w.WriteHeader(200)
			return
		case "/400":
			w.WriteHeader(400)
			return
		case "/401":
			w.WriteHeader(401)
			return
		case "/404":
			w.WriteHeader(404)
			return
		case "/500":
			w.WriteHeader(500)
			return

		// Return a predefined string as the response body
		case "/hello":
			w.Write([]byte("hello"))
			return

		// Return the value of the X-Test header as the response body
		case "/header":
			w.Write([]byte(r.Header.Get("X-Test")))
			return

		// Return the Host header as the response body
		case "/host":
			w.Write([]byte(r.Host))
			return

		// Echo POST body back to request
		case "/echo":
			if r.Method == http.MethodPost {
				in, err := io.ReadAll(r.Body)
				if err != nil {
					w.WriteHeader(500)
					return
				}
				r.Body.Close()
				_, _ = w.Write(in)
				w.WriteHeader(200)
				return
			}
		}

	}))
}

func TestExecute(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	tests := []struct {
		name    string
		config  map[string]string
		want    []byte
		wantErr bool
	}{
		{"Expected 200", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/200", ts.URL), "expectCode": "200"}, []byte{}, false},
		{"Expected 400", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/400", ts.URL), "expectCode": "400"}, []byte{}, false},
		{"Expected 404", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/404", ts.URL), "expectCode": "404"}, []byte{}, false},
		{"Unexpected 400 is error", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/400", ts.URL), "expectCode": "200"}, []byte{}, true},
		{"Empty URL is error", map[string]string{"method": "GET", "url": "", "expectCode": "200"}, []byte{}, true},
		{"Empty method is error", map[string]string{"method": "", "url": fmt.Sprintf("%s/200", ts.URL), "expectCode": "200"}, []byte{}, true},
		{"Expected GET Response", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/hello", ts.URL), "expectCode": "200"}, []byte("hello"), false},
		{"Expected POST Response", map[string]string{"method": "POST", "url": fmt.Sprintf("%s/echo", ts.URL), "body": "this is a post body", "expectBody": "this is a post body", "expectCode": "200"}, []byte("this is a post body"), false},
		{"Unexpected POST Response is error", map[string]string{"method": "POST", "url": fmt.Sprintf("%s/echo", ts.URL), "body": "this is a post body", "expectBody": "not this", "expectCode": "200"}, []byte("this is a post body"), true},
		{"Header value with colons", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/header", ts.URL), "headers": `["X-Test: https://example.com:8080/a"]`, "expectCode": "200"}, []byte("https://example.com:8080/a"), false},
		{"Host header with port", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/host", ts.URL), "headers": `["Host: dkron.io:8080"]`, "expectCode": "200"}, []byte("dkron.io:8080"), false},
		{"Header without colon is ignored", map[string]string{"method": "GET", "url": fmt.Sprintf("%s/header", ts.URL), "headers": `["X-Test", "X-Test: value"]`, "expectCode": "200"}, []byte("Error: ignoring header without a colon\nvalue"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			http := New()
			pa := &types.ExecuteRequest{
				JobName: tt.name,
				Config:  tt.config,
			}
			// Err is always nil from http.Execute()
			got, _ := http.Execute(pa, nil)
			if (got.Error != "") != tt.wantErr {
				t.Errorf("HTTP.Execute().Error = %v, wantErr %v", got.Error, tt.wantErr)
				return
			}

			if !bytes.Equal(got.Output, tt.want) {
				t.Errorf("HTTP.Execute().Output = %s, want %s", got.Output, tt.want)
			}

		})
	}
}

func generateTestCA(t *testing.T, commonName string) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			CommonName: commonName,
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, key, certPEM
}

func generateSignedCert(t *testing.T, caCert *x509.Certificate, caKey *ecdsa.PrivateKey, tmpl *x509.Certificate) (tls.Certificate, []byte, []byte) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})

	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	return tlsCert, certPEM, keyPEM
}

func writeTestPEMFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func TestNoVerifyPeer(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	t.Run("succeeds with tlsNoVerifyPeer", func(t *testing.T) {
		pa := &types.ExecuteRequest{
			JobName: "testJob",
			Config: map[string]string{
				"method":          "GET",
				"url":             ts.URL,
				"expectCode":      "200",
				"debug":           "true",
				"tlsNoVerifyPeer": "true",
			},
		}
		executor := New()
		output, _ := executor.Execute(pa, nil)
		assert.Empty(t, output.Error)
		assert.NotContains(t, string(output.Output), "Warning:")
	})

	t.Run("fails without tlsNoVerifyPeer", func(t *testing.T) {
		pa := &types.ExecuteRequest{
			JobName: "testJob",
			Config: map[string]string{
				"method":     "GET",
				"url":        ts.URL,
				"expectCode": "200",
			},
		}
		executor := New()
		output, _ := executor.Execute(pa, nil)
		assert.NotEmpty(t, output.Error)
	})
}

func TestClientSSLCert(t *testing.T) {
	tmpDir := t.TempDir()

	serverCACert, serverCAKey, serverCAPEM := generateTestCA(t, "dkron-test-server-ca")
	serverCert, _, _ := generateSignedCert(t, serverCACert, serverCAKey, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject: pkix.Name{
			CommonName: "localhost",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		DNSNames:              []string{"localhost"},
	})

	clientCACert, clientCAKey, clientCAPEM := generateTestCA(t, "dkron-test-client-ca")
	_, clientCertPEM, clientKeyPEM := generateSignedCert(t, clientCACert, clientCAKey, &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject: pkix.Name{
			CommonName: "dkron-test-client",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	})

	serverCAFile := writeTestPEMFile(t, tmpDir, "server-ca.pem", serverCAPEM)
	clientCertFile := writeTestPEMFile(t, tmpDir, "client.pem", clientCertPEM)
	clientKeyFile := writeTestPEMFile(t, tmpDir, "client-key.pem", clientKeyPEM)

	clientCAPool := x509.NewCertPool()
	require.True(t, clientCAPool.AppendCertsFromPEM(clientCAPEM))

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAPool,
	}
	ts.StartTLS()
	defer ts.Close()

	t.Run("succeeds with valid client certificate", func(t *testing.T) {
		pa := &types.ExecuteRequest{
			JobName: "testJob",
			Config: map[string]string{
				"method":                "GET",
				"url":                   ts.URL,
				"expectCode":            "200",
				"debug":                 "true",
				"tlsCertificateFile":    clientCertFile,
				"tlsCertificateKeyFile": clientKeyFile,
				"tlsRootCAsFile":        serverCAFile,
			},
		}
		executor := New()
		output, _ := executor.Execute(pa, nil)
		assert.Empty(t, output.Error)
		assert.NotContains(t, string(output.Output), "Warning:")
	})

	t.Run("fails without client certificate", func(t *testing.T) {
		pa := &types.ExecuteRequest{
			JobName: "testJob",
			Config: map[string]string{
				"method":         "GET",
				"url":            ts.URL,
				"expectCode":     "200",
				"tlsRootCAsFile": serverCAFile,
			},
		}
		executor := New()
		output, _ := executor.Execute(pa, nil)
		assert.NotEmpty(t, output.Error)
	})
}

func TestRootCA(t *testing.T) {
	tmpDir := t.TempDir()

	caCert, caKey, caPEM := generateTestCA(t, "dkron-test-root-ca")
	serverCert, _, _ := generateSignedCert(t, caCert, caKey, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject: pkix.Name{
			CommonName: "localhost",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		DNSNames:              []string{"localhost"},
	})

	caFile := writeTestPEMFile(t, tmpDir, "root-ca.pem", caPEM)

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	ts.Config.ErrorLog = log.New(io.Discard, "", 0)
	ts.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
	}
	ts.StartTLS()
	defer ts.Close()

	t.Run("succeeds with custom root CA", func(t *testing.T) {
		pa := &types.ExecuteRequest{
			JobName: "testJob",
			Config: map[string]string{
				"method":         "GET",
				"url":            ts.URL,
				"expectCode":     "200",
				"debug":          "true",
				"tlsRootCAsFile": caFile,
			},
		}
		executor := New()
		output, _ := executor.Execute(pa, nil)
		assert.Empty(t, output.Error)
		assert.NotContains(t, string(output.Output), "Warning:")
	})

	t.Run("fails without custom root CA", func(t *testing.T) {
		pa := &types.ExecuteRequest{
			JobName: "testJob",
			Config: map[string]string{
				"method":     "GET",
				"url":        ts.URL,
				"expectCode": "200",
			},
		}
		executor := New()
		output, _ := executor.Execute(pa, nil)
		assert.NotEmpty(t, output.Error)
	})
}

// TestClientPoolMemoryLeak tests that the client pool doesn't grow unbounded
func TestClientPoolMemoryLeak(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	httpExecutor := New()
	
	// Get initial memory stats
	var m1, m2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m1)
	
	// Simulate many different configurations to fill the client pool
	// Use different combinations of TLS configs to create unique client pool keys
	for i := 0; i < 1000; i++ {
		config := map[string]string{
			"method":              "GET",
			"url":                 fmt.Sprintf("%s/200", ts.URL),
			"expectCode":          "200",
			"timeout":             fmt.Sprintf("%d", 30+i%100),                 // Different timeout values
			"tlsRootCAsFile":      fmt.Sprintf("/tmp/fake%d.crt", i%100),        // Different fake TLS files
			"tlsCertificateFile":  fmt.Sprintf("/tmp/cert%d.pem", i%100),        // Different fake cert files
			"tlsCertificateKeyFile": fmt.Sprintf("/tmp/key%d.pem", i%100),       // Different fake key files
		}
		
		pa := &types.ExecuteRequest{
			JobName: fmt.Sprintf("testJob%d", i),
			Config:  config,
		}
		
		// We expect this to fail due to file not found, but the client should still be cached
		httpExecutor.ExecuteImpl(pa)
	}
	
	// Check memory usage after creating many clients
	runtime.GC()
	runtime.ReadMemStats(&m2)
	
	// Check that client pool size is reasonable
	poolSize := httpExecutor.clientPool.Len()
	t.Logf("Client pool size: %d", poolSize)
	assert.LessOrEqual(t, poolSize, maxClientPoolSize, "Client pool should be capped at max size")
	assert.Greater(t, poolSize, 10, "Client pool should have many entries for diverse configurations")
}

// TestClientPoolKeyCollisions tests for unintended client sharing due to poor key generation
func TestClientPoolKeyCollisions(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	httpExecutor := New()
	
	// These two configurations should create different clients but currently don't
	// due to poor key generation (simple string concatenation)
	config1 := map[string]string{
		"method":     "GET",
		"url":        fmt.Sprintf("%s/200", ts.URL),
		"expectCode": "200",
		"timeout":    "30", // timeout = "30"
		"tlsRootCAsFile": "file.crt", // tlsRootCAsFile = "file.crt"
	}
	
	config2 := map[string]string{
		"method":     "GET", 
		"url":        fmt.Sprintf("%s/200", ts.URL),
		"expectCode": "200",
		"timeout":    "3", // timeout = "3"
		"tlsRootCAsFile": "0file.crt", // tlsRootCAsFile = "0file.crt"
	}
	
	// The concatenated keys would be:
	// config1: "30" + "file.crt" + "" + "" = "30file.crt"
	// config2: "3" + "0file.crt" + "" + "" = "30file.crt"
	// These are identical! This is a collision bug.
	
	pa1 := &types.ExecuteRequest{JobName: "test1", Config: config1}
	pa2 := &types.ExecuteRequest{JobName: "test2", Config: config2}
	
	// Execute both
	httpExecutor.ExecuteImpl(pa1)
	httpExecutor.ExecuteImpl(pa2)
	
	// Due to the collision, only one client should be in the pool
	poolSize := httpExecutor.clientPool.Len()
	t.Logf("Client pool size after potential collision: %d", poolSize)
	
	// With the fix, different configs should create different clients
	assert.Equal(t, 2, poolSize, "Proper key generation should prevent unintended client sharing")
}
