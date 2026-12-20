use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use crate::proto::*;

pub const MAX_INLINE_FILE_BYTES: u64 = 8 << 20;

pub fn platform_os_arch() -> String {
    let os = match std::env::consts::OS {
        "macos" => "darwin",
        other => other,
    };
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    format!("{os}/{arch}")
}

pub fn platform_separator() -> &'static str {
    if cfg!(windows) {
        "\\"
    } else {
        "/"
    }
}

pub fn platform_root() -> (&'static str, &'static str) {
    if cfg!(windows) {
        ("", "此电脑")
    } else {
        ("/", "/")
    }
}

pub fn user_home_dir() -> Result<String, String> {
    #[cfg(windows)]
    {
        if let Ok(p) = std::env::var("USERPROFILE") {
            let t = p.trim();
            if !t.is_empty() {
                return Ok(t.to_string());
            }
        }
        if let (Ok(d), Ok(p)) = (std::env::var("HOMEDRIVE"), std::env::var("HOMEPATH")) {
            let combined = format!("{d}{p}");
            let t = combined.trim();
            if !t.is_empty() {
                return Ok(t.to_string());
            }
        }
        if let Ok(p) = std::env::var("HOME") {
            let t = p.trim();
            if !t.is_empty() {
                return Ok(t.to_string());
            }
        }
        Err("machine-files: user home directory is not set".to_string())
    }
    #[cfg(not(windows))]
    {
        if let Ok(p) = std::env::var("HOME") {
            let t = p.trim();
            if !t.is_empty() {
                return Ok(t.to_string());
            }
        }
        Err("machine-files: $HOME is not set".to_string())
    }
}

pub fn classify_file_type_label(name: &str) -> String {
    if name.starts_with('.') && !name[1..].contains('.') {
        return "文件".to_string();
    }
    let Some(idx) = name.rfind('.') else {
        return "文件".to_string();
    };
    if idx == name.len() - 1 {
        return "文件".to_string();
    }
    let ext = name[idx + 1..].to_ascii_lowercase();
    let label = match ext.as_str() {
        "md" => "Markdown 源文件",
        "ts" | "tsx" => "TypeScript 文件",
        "js" => "JavaScript 文件",
        "mjs" => "JavaScript 模块",
        "json" => "JSON 源文件",
        "jsonl" => "JSONL 文件",
        "yaml" | "yml" => "YAML 文件",
        "go" => "Go 源文件",
        "work" => "WORK 文件",
        "proto" => "Protobuf 契约",
        "py" => "Python 文件",
        "rs" => "Rust 源文件",
        "css" => "CSS 样式表",
        "html" => "HTML 文档",
        "svg" => "SVG 矢量图",
        "png" => "PNG 图像",
        "jpg" | "jpeg" => "JPEG 图像",
        "webp" => "WebP 图像",
        "pdf" => "PDF 文档",
        "zip" => "压缩归档文件",
        "exe" => "应用程序",
        _ => return format!("{} 文件", ext.to_ascii_uppercase()),
    };
    label.to_string()
}

pub fn validate_leaf_name(name: &str) -> Result<String, String> {
    let trimmed = name.trim();
    if trimmed.is_empty() {
        return Err("machine-files: invalid or unsafe file/folder name: empty".to_string());
    }
    if trimmed == "." || trimmed == ".." {
        return Err("machine-files: invalid or unsafe file/folder name: relative segment".to_string());
    }
    if trimmed.ends_with('.') || trimmed.ends_with(' ') {
        return Err("machine-files: invalid or unsafe file/folder name: trailing dot or space".to_string());
    }
    for ch in trimmed.chars() {
        if (ch as u32) < 0x20 || matches!(ch, '/' | '\\' | '<' | '>' | ':' | '"' | '|' | '?' | '*') {
            return Err(format!("machine-files: invalid or unsafe file/folder name: illegal character {ch:?}"));
        }
    }
    let stem = trimmed
        .split('.')
        .next()
        .unwrap_or(trimmed)
        .to_ascii_uppercase();
    if matches!(
        stem.as_str(),
        "CON"
            | "PRN"
            | "AUX"
            | "NUL"
            | "COM1"
            | "COM2"
            | "COM3"
            | "COM4"
            | "COM5"
            | "COM6"
            | "COM7"
            | "COM8"
            | "COM9"
            | "LPT1"
            | "LPT2"
            | "LPT3"
            | "LPT4"
            | "LPT5"
            | "LPT6"
            | "LPT7"
            | "LPT8"
            | "LPT9"
    ) {
        return Err(format!(
            "machine-files: invalid or unsafe file/folder name: reserved device name {trimmed:?}"
        ));
    }
    Ok(trimmed.to_string())
}

pub fn image_mime(path: &str) -> Option<&'static str> {
    let ext = Path::new(path)
        .extension()
        .and_then(|s| s.to_str())?
        .to_ascii_lowercase();
    match ext.as_str() {
        "png" => Some("image/png"),
        "jpg" | "jpeg" => Some("image/jpeg"),
        "gif" => Some("image/gif"),
        "webp" => Some("image/webp"),
        "svg" => Some("image/svg+xml"),
        "bmp" => Some("image/bmp"),
        "ico" => Some("image/x-icon"),
        "avif" => Some("image/avif"),
        _ => None,
    }
}

pub fn likely_binary(data: &[u8]) -> bool {
    let sample = &data[..data.len().min(8192)];
    if sample.contains(&0) {
        return true;
    }
    if std::str::from_utf8(sample).is_ok() {
        return false;
    }
    let bad = sample
        .iter()
        .filter(|&&b| b < 0x09 || (b > 0x0d && b < 0x20))
        .count();
    bad * 10 > sample.len()
}

pub fn normalize_lf(s: &str) -> String {
    if !s.contains('\r') {
        return s.to_string();
    }
    s.replace("\r\n", "\n").replace('\r', "\n")
}

pub fn sniff_image_dimensions(data: &[u8]) -> Option<ImageDimensions> {
    // PNG
    if data.len() >= 24 && &data[0..8] == b"\x89PNG\r\n\x1a\n" {
        let w = u32::from_be_bytes([data[16], data[17], data[18], data[19]]);
        let h = u32::from_be_bytes([data[20], data[21], data[22], data[23]]);
        if w > 0 && h > 0 {
            return Some(ImageDimensions {
                width: w,
                height: h,
                format: "png".to_string(),
            });
        }
    }
    // GIF
    if data.len() >= 10 && (&data[0..6] == b"GIF87a" || &data[0..6] == b"GIF89a") {
        let w = u16::from_le_bytes([data[6], data[7]]) as u32;
        let h = u16::from_le_bytes([data[8], data[9]]) as u32;
        if w > 0 && h > 0 {
            return Some(ImageDimensions {
                width: w,
                height: h,
                format: "gif".to_string(),
            });
        }
    }
    // BMP
    if data.len() >= 26 && &data[0..2] == b"BM" {
        let w = i32::from_le_bytes([data[18], data[19], data[20], data[21]]).unsigned_abs();
        let h = i32::from_le_bytes([data[22], data[23], data[24], data[25]]).unsigned_abs();
        if w > 0 && h > 0 {
            return Some(ImageDimensions {
                width: w,
                height: h,
                format: "bmp".to_string(),
            });
        }
    }
    // WebP
    if data.len() >= 30 && &data[0..4] == b"RIFF" && &data[8..12] == b"WEBP" {
        let chunk = &data[12..16];
        if chunk == b"VP8X" && data.len() >= 30 {
            let w = 1 + (data[24] as u32 | ((data[25] as u32) << 8) | ((data[26] as u32) << 16));
            let h = 1 + (data[27] as u32 | ((data[28] as u32) << 8) | ((data[29] as u32) << 16));
            return Some(ImageDimensions {
                width: w,
                height: h,
                format: "webp".to_string(),
            });
        }
        if chunk == b"VP8 " && data.len() >= 30 {
            let w = (u16::from_le_bytes([data[26], data[27]]) & 0x3fff) as u32;
            let h = (u16::from_le_bytes([data[28], data[29]]) & 0x3fff) as u32;
            if w > 0 && h > 0 {
                return Some(ImageDimensions {
                    width: w,
                    height: h,
                    format: "webp".to_string(),
                });
            }
        }
        if chunk == b"VP8L" && data.len() >= 25 {
            let b0 = data[21] as u32;
            let b1 = data[22] as u32;
            let b2 = data[23] as u32;
            let b3 = data[24] as u32;
            let w = 1 + (b0 | ((b1 & 0x3f) << 8));
            let h = 1 + ((b1 >> 6) | (b2 << 2) | ((b3 & 0x0f) << 10));
            return Some(ImageDimensions {
                width: w,
                height: h,
                format: "webp".to_string(),
            });
        }
    }
    // JPEG
    if data.len() >= 4 && data[0] == 0xFF && data[1] == 0xD8 {
        let mut i = 2usize;
        while i + 9 < data.len() {
            if data[i] != 0xFF {
                i += 1;
                continue;
            }
            while i < data.len() && data[i] == 0xFF {
                i += 1;
            }
            if i >= data.len() {
                break;
            }
            let marker = data[i];
            i += 1;
            if marker == 0xD9 || marker == 0xDA {
                break;
            }
            if i + 2 > data.len() {
                break;
            }
            let seg_len = u16::from_be_bytes([data[i], data[i + 1]]) as usize;
            if seg_len < 2 || i + seg_len > data.len() {
                break;
            }
            if matches!(
                marker,
                0xC0 | 0xC1 | 0xC2 | 0xC3 | 0xC5 | 0xC6 | 0xC7 | 0xC9 | 0xCA | 0xCB | 0xCD | 0xCE | 0xCF
            ) && seg_len >= 7
            {
                let h = u16::from_be_bytes([data[i + 3], data[i + 4]]) as u32;
                let w = u16::from_be_bytes([data[i + 5], data[i + 6]]) as u32;
                if w > 0 && h > 0 {
                    return Some(ImageDimensions {
                        width: w,
                        height: h,
                        format: "jpeg".to_string(),
                    });
                }
            }
            i += seg_len;
        }
    }
    None
}

pub fn system_time_ms(t: SystemTime) -> i64 {
    t.duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

#[cfg(windows)]
pub fn list_logical_drives(_timeout: Duration) -> Vec<FsEntry> {
    #[link(name = "kernel32")]
    extern "system" {
        fn GetLogicalDrives() -> u32;
        fn GetDriveTypeW(root_path_name: *const u16) -> u32;
    }
    let mask = unsafe { GetLogicalDrives() };
    let mut out = Vec::new();
    for i in 0..26u32 {
        if (mask & (1 << i)) == 0 {
            continue;
        }
        let ch = (b'A' + i as u8) as char;
        let letter = format!("{ch}:");
        let root = format!("{ch}:\\");
        let wide: Vec<u16> = root.encode_utf16().chain(std::iter::once(0)).collect();
        let dtype = unsafe { GetDriveTypeW(wide.as_ptr()) };
        if dtype == 0 || dtype == 1 {
            continue;
        }
        out.push(FsEntry {
            name: format!("本地磁盘 ({letter})"),
            path: root,
            kind: FS_ENTRY_KIND_DRIVE,
            modified_unix_ms: 0,
            byte_size: 0,
            type_label: "本地磁盘".to_string(),
            node_id: String::new(),
        });
    }
    out
}

#[cfg(not(windows))]
pub fn list_logical_drives(_timeout: Duration) -> Vec<FsEntry> {
    let mut out = vec![FsEntry {
        name: "/".to_string(),
        path: "/".to_string(),
        kind: FS_ENTRY_KIND_DRIVE,
        modified_unix_ms: 0,
        byte_size: 0,
        type_label: "本地磁盘".to_string(),
        node_id: String::new(),
    }];
    #[cfg(target_os = "macos")]
    if let Ok(rd) = fs::read_dir("/Volumes") {
        for ent in rd.flatten() {
            let name = ent.file_name().to_string_lossy().to_string();
            let path = ent.path().to_string_lossy().to_string();
            if !name.is_empty() && !name.starts_with('.') {
                out.push(FsEntry {
                    name,
                    path,
                    kind: FS_ENTRY_KIND_DRIVE,
                    modified_unix_ms: 0,
                    byte_size: 0,
                    type_label: "本地磁盘".to_string(),
                    node_id: String::new(),
                });
            }
        }
    }
    out
}

pub fn read_directory_native(dir_path: &str) -> io::Result<Option<Vec<FsEntry>>> {
    let trimmed = dir_path.trim();
    if cfg!(windows) && trimmed.is_empty() {
        return Ok(Some(list_logical_drives(Duration::from_millis(250))));
    }
    let clean = if trimmed.is_empty() {
        "/".to_string()
    } else if cfg!(windows) && trimmed.len() == 2 && trimmed.as_bytes()[1] == b':' {
        format!("{trimmed}\\")
    } else {
        trimmed.to_string()
    };

    let rd = match fs::read_dir(&clean) {
        Ok(r) => r,
        Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(e),
    };

    let mut out = Vec::new();
    for ent in rd.flatten() {
        let name = ent.file_name().to_string_lossy().to_string();
        if name.is_empty() || name == "." || name == ".." {
            continue;
        }
        let full = ent.path().to_string_lossy().to_string();
        let meta = ent.metadata().ok();
        let is_dir = meta
            .as_ref()
            .map(|m| m.is_dir())
            .unwrap_or_else(|| ent.file_type().map(|ft| ft.is_dir()).unwrap_or(false));
        let mod_ms = meta
            .as_ref()
            .and_then(|m| m.modified().ok())
            .map(system_time_ms)
            .unwrap_or(0);
        let size = if is_dir {
            0
        } else {
            meta.as_ref().map(|m| m.len()).unwrap_or(0)
        };
        if is_dir {
            out.push(FsEntry {
                name,
                path: full,
                kind: FS_ENTRY_KIND_FOLDER,
                modified_unix_ms: mod_ms,
                byte_size: 0,
                type_label: "文件夹".to_string(),
                node_id: String::new(),
            });
        } else {
            let label = classify_file_type_label(&name);
            out.push(FsEntry {
                name,
                path: full,
                kind: FS_ENTRY_KIND_FILE,
                modified_unix_ms: mod_ms,
                byte_size: size,
                type_label: label,
                node_id: String::new(),
            });
        }
    }
    Ok(Some(out))
}

pub fn open_with_system_default(path: &str) -> Result<(), String> {
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        const DETACHED_PROCESS: u32 = 0x0000_0008;
        Command::new("rundll32.exe")
            .args(["url.dll,FileProtocolHandler", path])
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .creation_flags(CREATE_NO_WINDOW | DETACHED_PROCESS)
            .spawn()
            .map_err(|e| format!("machine-files: open {path}: {e}"))?;
        Ok(())
    }
    #[cfg(target_os = "macos")]
    {
        Command::new("open")
            .arg(path)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|e| format!("machine-files: open {path}: {e}"))?;
        Ok(())
    }
    #[cfg(all(not(windows), not(target_os = "macos")))]
    {
        Command::new("xdg-open")
            .arg(path)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|e| format!("machine-files: open {path}: {e}"))?;
        Ok(())
    }
}

pub fn clean_path_str(p: &str) -> String {
    let pb = PathBuf::from(p.trim());
    pb.to_string_lossy().to_string()
}
