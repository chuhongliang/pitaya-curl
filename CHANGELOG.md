# Changelog

All notable changes to this project will be documented in this file. The
project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

- Complete the request execution pipeline and convenience method API.
- Enforce request, success-response, and error-response body limits while
  streaming.
- Add explicit idempotency-aware retries with backoff, jitter, `Retry-After`,
  cancellation, and replayability checks.
- Harden URL resolution, redirect limits, cross-origin sensitive-header
  stripping, request header validation, and error/log redaction.
- Add regression tests, a compilable example, and detailed English and Chinese
  documentation.

## [0.1.0] - 2026-08-31

- Add an immutable, concurrency-safe HTTP client built on `net/http`.
- Add instance defaults, per-request overrides, JSON/Form/Bytes/Stream bodies,
  structured responses, and typed errors.
- Add interceptors, Bearer and Basic authentication, request IDs, safe logging,
  bounded response bodies, redirect protection, and explicit retry policies.
- Add detailed English and Chinese documentation.
