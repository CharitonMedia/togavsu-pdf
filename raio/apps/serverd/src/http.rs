//! Togavsu: new file for the Togavsu PDF module (raio-serverd).
//!
//! Minimal HTTP/1.1 plumbing for raio-serverd: one request per connection,
//! `Connection: close` on every response. The Go server is the only client and
//! talks to us over loopback, so this stays small on purpose. Request heads are
//! read with `engine_sidecar_core::read_request_head`, the same reader the
//! engine's auth proxy uses.

use serde_json::{json, Value};
use std::{
    io::{self, Read, Write},
    net::TcpStream,
};

/// Largest JSON body accepted on `/config`, `/ops/*` and `/tools/*`. Byte
/// arguments (binder exhibits, signature images) travel as JSON arrays, so the
/// cap is generous; `/engine/*` bodies are streamed and never buffered here.
pub const MAX_JSON_BODY_BYTES: usize = 256 * 1024 * 1024;

pub struct Request {
    pub method: String,
    pub target: String,
    pub path: String,
    pub headers: Vec<(String, String)>,
    pub head: Vec<u8>,
    pub buffered_body: Vec<u8>,
}

impl Request {
    pub fn read(stream: &mut TcpStream) -> io::Result<Self> {
        let (head, buffered_body) = engine_sidecar_core::read_request_head(stream)?;
        let text = std::str::from_utf8(&head)
            .map_err(|_| io::Error::new(io::ErrorKind::InvalidData, "request head is not UTF-8"))?;
        let mut lines = text.split("\r\n");
        let request_line = lines.next().unwrap_or_default();
        let mut parts = request_line.split_whitespace();
        let method = parts.next().unwrap_or_default().to_string();
        let target = parts.next().unwrap_or_default().to_string();
        if method.is_empty() || !target.starts_with('/') {
            return Err(io::Error::new(
                io::ErrorKind::InvalidData,
                "malformed request line",
            ));
        }
        let path = target
            .split_once('?')
            .map_or(target.as_str(), |(path, _)| path)
            .to_string();
        let headers = lines
            .filter(|line| !line.is_empty())
            .filter_map(|line| line.split_once(':'))
            .map(|(name, value)| (name.trim().to_string(), value.trim().to_string()))
            .collect();
        Ok(Self {
            method,
            target,
            path,
            headers,
            head,
            buffered_body,
        })
    }

    pub fn header(&self, name: &str) -> Option<&str> {
        self.headers
            .iter()
            .find(|(header, _)| header.eq_ignore_ascii_case(name))
            .map(|(_, value)| value.as_str())
    }

    /// Read the whole body (Content-Length or chunked), refusing anything over
    /// [`MAX_JSON_BODY_BYTES`].
    pub fn read_body(&mut self, stream: &mut TcpStream) -> Result<Vec<u8>, ApiError> {
        let chunked = self
            .header("transfer-encoding")
            .is_some_and(|value| value.to_ascii_lowercase().contains("chunked"));
        if chunked {
            return read_chunked(stream, std::mem::take(&mut self.buffered_body));
        }
        let length = match self.header("content-length") {
            Some(value) => value
                .parse::<usize>()
                .map_err(|_| ApiError::bad_request("Content-Length is not a number."))?,
            None => 0,
        };
        if length > MAX_JSON_BODY_BYTES {
            return Err(ApiError::new(
                413,
                "INVALID_INPUT",
                "Request body is too large.",
            ));
        }
        let mut body = std::mem::take(&mut self.buffered_body);
        if body.len() > length {
            body.truncate(length);
        }
        let mut remaining = length - body.len();
        let mut chunk = [0_u8; 64 * 1024];
        while remaining > 0 {
            let want = remaining.min(chunk.len());
            let read = stream
                .read(&mut chunk[..want])
                .map_err(|_| ApiError::bad_request("Request body ended early."))?;
            if read == 0 {
                return Err(ApiError::bad_request("Request body ended early."));
            }
            body.extend_from_slice(&chunk[..read]);
            remaining -= read;
        }
        Ok(body)
    }

    pub fn json_body(&mut self, stream: &mut TcpStream) -> Result<Value, ApiError> {
        let body = self.read_body(stream)?;
        if body.iter().all(u8::is_ascii_whitespace) {
            return Ok(json!({}));
        }
        serde_json::from_slice(&body).map_err(|error| {
            ApiError::bad_request(format!("Request body is not valid JSON: {error}"))
        })
    }
}

fn read_chunked(stream: &mut TcpStream, mut pending: Vec<u8>) -> Result<Vec<u8>, ApiError> {
    let mut body = Vec::new();
    loop {
        let line = take_line(stream, &mut pending)?;
        let size_text = line.split(';').next().unwrap_or_default().trim();
        let size = usize::from_str_radix(size_text, 16)
            .map_err(|_| ApiError::bad_request("Malformed chunked body."))?;
        if size == 0 {
            // Trailers end with an empty line.
            loop {
                if take_line(stream, &mut pending)?.is_empty() {
                    return Ok(body);
                }
            }
        }
        if body.len() + size > MAX_JSON_BODY_BYTES {
            return Err(ApiError::new(
                413,
                "INVALID_INPUT",
                "Request body is too large.",
            ));
        }
        fill(stream, &mut pending, size + 2)?;
        body.extend_from_slice(&pending[..size]);
        pending.drain(..size + 2);
    }
}

fn fill(stream: &mut TcpStream, pending: &mut Vec<u8>, want: usize) -> Result<(), ApiError> {
    let mut chunk = [0_u8; 64 * 1024];
    while pending.len() < want {
        let read = stream
            .read(&mut chunk)
            .map_err(|_| ApiError::bad_request("Request body ended early."))?;
        if read == 0 {
            return Err(ApiError::bad_request("Request body ended early."));
        }
        pending.extend_from_slice(&chunk[..read]);
    }
    Ok(())
}

fn take_line(stream: &mut TcpStream, pending: &mut Vec<u8>) -> Result<String, ApiError> {
    let mut chunk = [0_u8; 1024];
    loop {
        if let Some(index) = pending.windows(2).position(|window| window == b"\r\n") {
            let line = String::from_utf8_lossy(&pending[..index]).to_string();
            pending.drain(..index + 2);
            return Ok(line);
        }
        if pending.len() > 64 * 1024 {
            return Err(ApiError::bad_request("Malformed chunked body."));
        }
        let read = stream
            .read(&mut chunk)
            .map_err(|_| ApiError::bad_request("Request body ended early."))?;
        if read == 0 {
            return Err(ApiError::bad_request("Request body ended early."));
        }
        pending.extend_from_slice(&chunk[..read]);
    }
}

/// An error answered before a call starts: plain JSON with an HTTP 4xx/5xx.
#[derive(Debug, Clone)]
pub struct ApiError {
    pub status: u16,
    pub code: String,
    pub message: String,
}

impl ApiError {
    pub fn new(status: u16, code: impl Into<String>, message: impl Into<String>) -> Self {
        Self {
            status,
            code: code.into(),
            message: message.into(),
        }
    }

    pub fn bad_request(message: impl Into<String>) -> Self {
        Self::new(400, "INVALID_INPUT", message)
    }

    pub fn body(&self) -> Value {
        json!({ "error": { "code": self.code, "message": self.message } })
    }
}

fn reason(status: u16) -> &'static str {
    match status {
        200 => "OK",
        400 => "Bad Request",
        401 => "Unauthorized",
        404 => "Not Found",
        405 => "Method Not Allowed",
        409 => "Conflict",
        413 => "Payload Too Large",
        500 => "Internal Server Error",
        502 => "Bad Gateway",
        503 => "Service Unavailable",
        _ => "Error",
    }
}

pub fn write_json(stream: &mut TcpStream, status: u16, body: &Value) -> io::Result<()> {
    let payload = serde_json::to_vec(body).unwrap_or_else(|_| b"{}".to_vec());
    write!(
        stream,
        "HTTP/1.1 {status} {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
        reason(status),
        payload.len()
    )?;
    stream.write_all(&payload)?;
    stream.flush()
}

pub fn write_error(stream: &mut TcpStream, error: &ApiError) -> io::Result<()> {
    write_json(stream, error.status, &error.body())
}

/// Start an NDJSON stream. The body is delimited by the connection closing.
pub fn write_ndjson_head(stream: &mut TcpStream) -> io::Result<()> {
    stream.write_all(
        b"HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n",
    )?;
    stream.flush()
}

pub fn write_ndjson_line(stream: &mut TcpStream, value: &Value) -> io::Result<()> {
    let mut line = serde_json::to_vec(value).unwrap_or_else(|_| b"{}".to_vec());
    line.push(b'\n');
    stream.write_all(&line)?;
    stream.flush()
}

/// Whether the client has closed or reset the connection. Called while a call
/// streams, after the request was read whole: a read of zero bytes means the
/// peer closed. Only the calling thread uses the stream, so switching it to
/// non-blocking for the peek and back is safe.
pub fn client_closed(stream: &TcpStream) -> bool {
    if stream.set_nonblocking(true).is_err() {
        return false;
    }
    let mut byte = [0u8; 1];
    let closed = match stream.peek(&mut byte) {
        Ok(0) => true,
        Ok(_) => false,
        Err(error) => !matches!(
            error.kind(),
            io::ErrorKind::WouldBlock | io::ErrorKind::Interrupted
        ),
    };
    let _ = stream.set_nonblocking(false);
    closed
}
