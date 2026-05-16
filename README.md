# tonyi-webdav

A simple WebDAV server written in Go.

## Features

- WebDAV file server with Bearer token and Basic auth
- Path traversal protection
- Configurable body size limit
- Health check endpoint (`/healthz`)

## Environment Variables

| Variable | Required | Description |
|---|---|---|
| `ROOT` | Yes | Directory to serve |
| `PORT` | Yes | Port to listen on |
| `WEBDAV_PREFIX` | No | URL prefix for WebDAV |
| `MAX_BODY_MB` | Yes | Max request body size in MB |
| `WEBDAV_TOKEN` | Yes | Auth token (Bearer or Basic password) |
