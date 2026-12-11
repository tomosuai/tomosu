// Copyright 2026 Tomosu AI Inc and the Tomosu contributors
// SPDX-License-Identifier: AGPL-3.0-only
// Additional terms under AGPL section 7 apply: see ADDITIONAL-TERMS.md.

package ingest

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tomosuai/tomosu/engine/telemetry"
)

var httpPaths = map[string]telemetry.Signal{
	"/v1/traces": telemetry.Traces, "/v1/metrics": telemetry.Metrics, "/v1/logs": telemetry.Logs,
}

var grpcPaths = map[string]telemetry.Signal{
	"/opentelemetry.proto.collector.trace.v1.TraceService/Export":     telemetry.Traces,
	"/opentelemetry.proto.collector.metrics.v1.MetricsService/Export": telemetry.Metrics,
	"/opentelemetry.proto.collector.logs.v1.LogsService/Export":       telemetry.Logs,
}

var errTooLarge = errors.New("request too large")

func readLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errTooLarge
	}
	return b, nil
}

func gunzip(b []byte, max int64) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return readLimited(zr, max)
}

// HTTPHandler serves OTLP/HTTP (protobuf or JSON, optionally gzip) on
// /v1/traces, /v1/metrics and /v1/logs.
func (r *Receiver) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sig, ok := httpPaths[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		if req.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		r.requests.Add(1)
		if !r.enter() {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "busy, retry", http.StatusServiceUnavailable)
			return
		}
		defer r.leave()
		if !r.authorized(req) {
			r.reject(RejectAuth)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := readLimited(req.Body, r.cfg.MaxBodyBytes)
		if err == nil {
			switch strings.ToLower(req.Header.Get("Content-Encoding")) {
			case "", "identity":
			case "gzip":
				body, err = gunzip(body, r.cfg.MaxBodyBytes)
			default:
				r.reject(RejectEncoding)
				http.Error(w, "unsupported content encoding", http.StatusUnsupportedMediaType)
				return
			}
		}
		if errors.Is(err, errTooLarge) {
			r.reject(RejectTooLarge)
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			r.reject(RejectDecode)
			http.Error(w, "bad request body", http.StatusBadRequest)
			return
		}
		isJSON := strings.HasPrefix(req.Header.Get("Content-Type"), "application/json")
		b, err := telemetry.Decode(sig, body, isJSON)
		if err != nil {
			r.reject(RejectDecode)
			http.Error(w, "could not decode OTLP payload", http.StatusBadRequest)
			return
		}
		b.Source = source(req)
		r.Offer(b)
		// Always a quick success, even if the batch was shed: the collector
		// must never retry or back up because of this engine.
		if isJSON {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte("{}"))
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	})
}

// gRPC status codes used here.
const (
	grpcOK              = 0
	grpcInvalidArgument = 3
	grpcUnimplemented   = 12
	grpcUnavailable     = 14
	grpcUnauthenticated = 16
)

// GRPCHandler serves OTLP/gRPC. Export is a unary call, so it is handled
// directly over HTTP/2 (cleartext, via Go's built-in support) without a gRPC
// library: read one length-prefixed message, reply with an empty one.
func (r *Receiver) GRPCHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sig, ok := grpcPaths[req.URL.Path]
		if !ok || req.Method != http.MethodPost || !strings.HasPrefix(req.Header.Get("Content-Type"), "application/grpc") {
			grpcStatus(w, grpcUnimplemented, "unknown method")
			return
		}
		r.requests.Add(1)
		if !r.enter() {
			grpcStatus(w, grpcUnavailable, "busy, retry")
			return
		}
		defer r.leave()
		if !r.authorized(req) {
			r.reject(RejectAuth)
			grpcStatus(w, grpcUnauthenticated, "unauthorized")
			return
		}
		msg, err := readGRPCMessage(req, r.cfg.MaxBodyBytes)
		if err != nil {
			reason := RejectDecode
			if errors.Is(err, errTooLarge) {
				reason = RejectTooLarge
			} else if errors.Is(err, errEncoding) {
				reason = RejectEncoding
			}
			r.reject(reason)
			grpcStatus(w, grpcInvalidArgument, err.Error())
			return
		}
		b, err := telemetry.Decode(sig, msg, false)
		if err != nil {
			r.reject(RejectDecode)
			grpcStatus(w, grpcInvalidArgument, "could not decode OTLP payload")
			return
		}
		b.Source = source(req)
		r.Offer(b)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte{0, 0, 0, 0, 0}) // empty Export*ServiceResponse, uncompressed
		w.Header().Set("Grpc-Status", "0")
		w.Header().Set("Grpc-Message", "")
	})
}

var errEncoding = errors.New("unsupported grpc-encoding")

func readGRPCMessage(req *http.Request, max int64) ([]byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(req.Body, hdr[:]); err != nil {
		return nil, fmt.Errorf("reading message header: %w", err)
	}
	n := int64(binary.BigEndian.Uint32(hdr[1:]))
	if n > max {
		return nil, errTooLarge
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(req.Body, msg); err != nil {
		return nil, fmt.Errorf("reading message: %w", err)
	}
	if hdr[0] == 1 {
		switch strings.ToLower(req.Header.Get("Grpc-Encoding")) {
		case "gzip":
			return gunzip(msg, max)
		default:
			return nil, errEncoding
		}
	}
	return msg, nil
}

// grpcStatus writes a trailers-only gRPC response.
func grpcStatus(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Set("Grpc-Status", fmt.Sprint(code))
	w.Header().Set("Grpc-Message", msg)
	w.WriteHeader(http.StatusOK)
}

// Server returns an http.Server for addr that speaks HTTP/1.1 and cleartext
// HTTP/2 (needed for gRPC without TLS).
func Server(h http.Handler) *http.Server {
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	// A whole request, body included, must arrive within ReadTimeout, so a
	// slow sender cannot hold a connection and its handler (review C4); idle
	// connections are closed after IdleTimeout. Export requests are small
	// and unary, and console uploads are capped, so these are generous.
	return &http.Server{Handler: h, Protocols: p, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
}
