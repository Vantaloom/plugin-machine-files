mod fs_ops;
mod http_server;
mod proto;

use std::collections::{HashMap, HashSet};
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::{mpsc, Arc, Condvar, Mutex};
use std::thread;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use base64::Engine;
use serde::{Deserialize, Serialize};

use crate::fs_ops::*;
use crate::http_server::{
    decode_req, encode_resp, serve_loopback, ConnectError, PluginEnv, RawRequest, RawResponse,
};
use crate::proto::*;

const SVC_PREFIX: &str = "/vantaloom.plugins.machine_files.v1.MachineFilesService/";
const MAX_READDIR_WORKERS: usize = 16;
const DEFAULT_ENUM_TIMEOUT: Duration = Duration::from_millis(2500);
const MAX_DEDUP_ENTRIES: usize = 2048;

struct BoundedDedup<V> {
    max: usize,
    items: HashMap<String, V>,
    ring: Vec<String>,
    head: usize,
}

impl<V: Clone> BoundedDedup<V> {
    fn new(max: usize) -> Self {
        Self {
            max,
            items: HashMap::new(),
            ring: Vec::new(),
            head: 0,
        }
    }
    fn get(&self, key: &str) -> Option<V> {
        self.items.get(key).cloned()
    }
    fn put(&mut self, key: String, val: V) {
        if self.items.contains_key(&key) {
            self.items.insert(key, val);
            return;
        }
        if self.ring.len() < self.max {
            self.ring.push(key.clone());
        } else {
            let evict = self.ring[self.head].clone();
            self.items.remove(&evict);
            self.ring[self.head] = key.clone();
            self.head = (self.head + 1) % self.max;
        }
        self.items.insert(key, val);
    }
}

struct Semaphore {
    state: Mutex<usize>,
    cvar: Condvar,
    max: usize,
}

impl Semaphore {
    fn new(max: usize) -> Self {
        Self {
            state: Mutex::new(0),
            cvar: Condvar::new(),
            max,
        }
    }
    fn acquire_timeout(&self, timeout: Duration) -> bool {
        let mut count = self.state.lock().unwrap();
        let deadline = std::time::Instant::now() + timeout;
        while *count >= self.max {
            let now = std::time::Instant::now();
            if now >= deadline {
                return false;
            }
            let (guard, _) = self.cvar.wait_timeout(count, deadline - now).unwrap();
            count = guard;
        }
        *count += 1;
        true
    }
    fn release(&self) {
        let mut count = self.state.lock().unwrap();
        if *count > 0 {
            *count -= 1;
        }
        self.cvar.notify_one();
    }
}

#[derive(Clone, Debug, Serialize, Deserialize, Default)]
struct PersistedFavoritePlace {
    id: String,
    label: String,
    path: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    icon: String,
}

#[derive(Clone, Debug, Serialize, Deserialize, Default)]
struct PersistedFavoritesState {
    #[serde(default)]
    places: Vec<PersistedFavoritePlace>,
}

struct MachineFilesApp {
    node_id: String,
    fav_path: Option<PathBuf>,
    fav_mu: Mutex<Vec<PersistedFavoritePlace>>,
    dedup_create: Mutex<BoundedDedup<FsEntry>>,
    dedup_rename: Mutex<BoundedDedup<RenameEntryResponse>>,
    readdir_sem: Arc<Semaphore>,
}

impl MachineFilesApp {
    fn new(node_id: String, data_dir: String) -> Self {
        let fav_path = if data_dir.trim().is_empty() {
            None
        } else {
            Some(PathBuf::from(data_dir.trim()).join("config").join("machine-favorites.json"))
        };
        let initial = fav_path
            .as_ref()
            .and_then(|p| fs::read(p).ok())
            .and_then(|b| serde_json::from_slice::<PersistedFavoritesState>(&b).ok())
            .map(|s| s.places)
            .unwrap_or_default();
        Self {
            node_id: if node_id.trim().is_empty() {
                "local".to_string()
            } else {
                node_id.trim().to_string()
            },
            fav_path,
            fav_mu: Mutex::new(initial),
            dedup_create: Mutex::new(BoundedDedup::new(MAX_DEDUP_ENTRIES)),
            dedup_rename: Mutex::new(BoundedDedup::new(MAX_DEDUP_ENTRIES)),
            readdir_sem: Arc::new(Semaphore::new(MAX_READDIR_WORKERS)),
        }
    }

    fn save_favorites(&self, places: &[PersistedFavoritePlace]) -> Result<(), String> {
        let Some(ref path) = self.fav_path else {
            return Ok(());
        };
        if let Some(parent) = path.parent() {
            fs::create_dir_all(parent).map_err(|e| format!("create favorites dir: {e}"))?;
        }
        let state = PersistedFavoritesState {
            places: places.to_vec(),
        };
        let data = serde_json::to_vec_pretty(&state).map_err(|e| e.to_string())?;
        let tmp = path.with_extension("json.tmp");
        fs::write(&tmp, data).map_err(|e| format!("write favorites tmp: {e}"))?;
        fs::rename(&tmp, path).map_err(|e| format!("rename favorites: {e}"))?;
        Ok(())
    }

    fn handle(&self, req: &RawRequest) -> RawResponse {
        let Some(method) = req.path.strip_prefix(SVC_PREFIX) else {
            return ConnectError::not_found(format!("unknown procedure: {}", req.path))
                .into_response();
        };
        match method {
            "GetMachineMeta" => {
                let _parsed: GetMachineMetaRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.get_machine_meta() {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "ListDirectory" => {
                let parsed: ListDirectoryRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.list_directory(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "CreateDirectory" => {
                let parsed: CreateDirectoryRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.create_directory(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "RenameEntry" => {
                let parsed: RenameEntryRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.rename_entry(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "UpsertFavoritePlace" => {
                let parsed: UpsertFavoritePlaceRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.upsert_favorite_place(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "DeleteFavoritePlace" => {
                let parsed: DeleteFavoritePlaceRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.delete_favorite_place(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "ReadFile" => {
                let parsed: ReadFileRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.read_file(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            "OpenPath" => {
                let parsed: OpenPathRequest = match decode_req(req) {
                    Ok(v) => v,
                    Err(e) => return e.into_response(),
                };
                match self.open_path(parsed) {
                    Ok(resp) => encode_resp(req.codec, &resp),
                    Err(e) => e.into_response(),
                }
            }
            _ => ConnectError::not_found(format!("unknown procedure: {}", req.path))
                .into_response(),
        }
    }

    fn get_machine_meta(&self) -> Result<GetMachineMetaResponse, ConnectError> {
        let home = user_home_dir().map_err(ConnectError::failed_precondition)?;
        let (root_path, root_label) = platform_root();
        let home_label = if cfg!(windows) { "主文件夹" } else { "主目录" };

        let mut places = vec![FsPlace {
            id: "home".to_string(),
            label: home_label.to_string(),
            path: home.clone(),
            icon: "home".to_string(),
            pinned: false,
            section: PLACE_SECTION_TOP,
        }];

        let mut seen: HashSet<String> = HashSet::new();
        seen.insert(home.to_ascii_lowercase());

        let home_pb = PathBuf::from(&home);
        let quick = [
            ("desktop", "桌面", home_pb.join("Desktop"), "desktop"),
            ("downloads", "下载", home_pb.join("Downloads"), "downloads"),
            ("documents", "文档", home_pb.join("Documents"), "documents"),
            ("pictures", "图片", home_pb.join("Pictures"), "pictures"),
            ("home-projects", "Projects", home_pb.join("Projects"), "folder"),
        ];
        for (id, label, pb, icon) in quick {
            if pb.is_dir() {
                let p_str = pb.to_string_lossy().to_string();
                seen.insert(p_str.to_ascii_lowercase());
                places.push(FsPlace {
                    id: id.to_string(),
                    label: label.to_string(),
                    path: p_str,
                    icon: icon.to_string(),
                    pinned: true,
                    section: PLACE_SECTION_QUICK,
                });
            }
        }

        let favs = self.fav_mu.lock().unwrap().clone();
        for fav in favs {
            let key = fav.path.to_ascii_lowercase();
            if seen.contains(&key) {
                continue;
            }
            seen.insert(key);
            places.push(FsPlace {
                id: fav.id,
                label: fav.label,
                path: fav.path,
                icon: if fav.icon.is_empty() {
                    "folder".to_string()
                } else {
                    fav.icon
                },
                pinned: true,
                section: PLACE_SECTION_QUICK,
            });
        }

        for drv in list_logical_drives(Duration::from_millis(250)) {
            let id_suffix = drv
                .path
                .trim_end_matches(|c| c == '\\' || c == '/' || c == ':')
                .to_ascii_lowercase();
            places.push(FsPlace {
                id: format!("drive-{id_suffix}"),
                label: drv.name,
                path: drv.path,
                icon: "drive".to_string(),
                pinned: false,
                section: PLACE_SECTION_DRIVES,
            });
        }

        Ok(GetMachineMetaResponse {
            os_arch: platform_os_arch(),
            separator: platform_separator().to_string(),
            home_path: home,
            root_path: root_path.to_string(),
            root_label: root_label.to_string(),
            places,
            node_id: self.node_id.clone(),
        })
    }

    fn list_directory(
        &self,
        req: ListDirectoryRequest,
    ) -> Result<ListDirectoryResponse, ConnectError> {
        if !self.readdir_sem.acquire_timeout(DEFAULT_ENUM_TIMEOUT) {
            return Err(ConnectError::deadline_exceeded(format!(
                "machine-files: directory enumeration timed out (worker pool saturated): {}",
                req.path
            )));
        }
        let sem = Arc::clone(&self.readdir_sem);
        let target_path = req.path.clone();
        let (tx, rx) = mpsc::channel();
        thread::spawn(move || {
            let res = read_directory_native(&target_path);
            sem.release();
            let _ = tx.send(res);
        });

        let out = match rx.recv_timeout(DEFAULT_ENUM_TIMEOUT) {
            Ok(Ok(v)) => v,
            Ok(Err(e)) => return Err(connect_err_from_io(e)),
            Err(_) => {
                return Err(ConnectError::deadline_exceeded(format!(
                    "machine-files: directory enumeration timed out (offline/hung mount): {}",
                    req.path
                )));
            }
        };

        let Some(all) = out else {
            return Ok(ListDirectoryResponse {
                exists: false,
                page_meta: Some(PageMeta {
                    total_count: 0,
                    ..Default::default()
                }),
                entries: Vec::new(),
            });
        };

        let total = all.len() as u64;
        let mut start = 0usize;
        let mut limit = all.len();
        if let Some(page) = req.page {
            if page.limit > 0 {
                limit = page.limit as usize;
                if !page.cursor.is_empty() {
                    if let Ok(parsed) = page.cursor.parse::<usize>() {
                        start = parsed;
                    }
                }
            }
        }
        if start > all.len() {
            start = all.len();
        }
        let mut end = start.saturating_add(limit);
        let mut has_more = false;
        let mut next_cursor = String::new();
        if end < all.len() {
            has_more = true;
            next_cursor = end.to_string();
        } else {
            end = all.len();
        }

        let mut page_entries: Vec<FsEntry> = all[start..end].to_vec();
        for e in &mut page_entries {
            if e.node_id.is_empty() {
                e.node_id = self.node_id.clone();
            }
        }

        Ok(ListDirectoryResponse {
            exists: true,
            page_meta: Some(PageMeta {
                next_cursor,
                prev_cursor: String::new(),
                has_more,
                has_earlier: start > 0,
                total_count: total,
            }),
            entries: page_entries,
        })
    }

    fn create_directory(
        &self,
        req: CreateDirectoryRequest,
    ) -> Result<CreateDirectoryResponse, ConnectError> {
        let cmd_id = req
            .meta
            .as_ref()
            .map(|m| m.command_id.clone())
            .unwrap_or_default();
        if !cmd_id.is_empty() {
            if let Some(prev) = self.dedup_create.lock().unwrap().get(&cmd_id) {
                return Ok(CreateDirectoryResponse { entry: Some(prev) });
            }
        }
        let clean_base = validate_leaf_name(&req.name).map_err(ConnectError::invalid_argument)?;
        let mut dir = req.dir_path.trim().to_string();
        if dir.is_empty() {
            return Err(ConnectError::invalid_argument(
                "cannot mkdir at virtual drive root",
            ));
        }
        if cfg!(windows) && dir.len() == 2 && dir.as_bytes()[1] == b':' {
            dir.push('\\');
        }

        let mut chosen_name = String::new();
        let mut chosen_path = String::new();
        for n in 1..=1000usize {
            let cand = if n == 1 {
                clean_base.clone()
            } else {
                format!("{clean_base} ({n})")
            };
            let cand_pb = Path::new(&dir).join(&cand);
            match fs::create_dir(&cand_pb) {
                Ok(()) => {
                    chosen_name = cand;
                    chosen_path = cand_pb.to_string_lossy().to_string();
                    break;
                }
                Err(e) if e.kind() == io::ErrorKind::AlreadyExists => continue,
                Err(e) => return Err(ConnectError::permission_denied(e.to_string())),
            }
        }
        if chosen_path.is_empty() {
            return Err(ConnectError::resource_exhausted(
                "too many colliding folder names",
            ));
        }

        let entry = FsEntry {
            name: chosen_name,
            path: chosen_path,
            kind: FS_ENTRY_KIND_FOLDER,
            modified_unix_ms: system_time_ms(SystemTime::now()),
            byte_size: 0,
            type_label: "文件夹".to_string(),
            node_id: self.node_id.clone(),
        };
        if !cmd_id.is_empty() {
            self.dedup_create
                .lock()
                .unwrap()
                .put(cmd_id, entry.clone());
        }
        Ok(CreateDirectoryResponse { entry: Some(entry) })
    }

    fn rename_entry(&self, req: RenameEntryRequest) -> Result<RenameEntryResponse, ConnectError> {
        let cmd_id = req
            .meta
            .as_ref()
            .map(|m| m.command_id.clone())
            .unwrap_or_default();
        if !cmd_id.is_empty() {
            if let Some(prev) = self.dedup_rename.lock().unwrap().get(&cmd_id) {
                return Ok(prev);
            }
        }
        let clean_new = validate_leaf_name(&req.new_name).map_err(ConnectError::invalid_argument)?;
        let old_path = PathBuf::from(req.path.trim());
        let st = fs::symlink_metadata(&old_path).map_err(|e| ConnectError::not_found(e.to_string()))?;

        let parent = old_path.parent().unwrap_or_else(|| Path::new(""));
        let next_path = parent.join(&clean_new);
        let old_str = old_path.to_string_lossy().to_string();
        let next_str = next_path.to_string_lossy().to_string();
        if !old_str.eq_ignore_ascii_case(&next_str) && fs::symlink_metadata(&next_path).is_ok() {
            return Ok(RenameEntryResponse {
                conflict: true,
                entry: None,
            });
        }
        fs::rename(&old_path, &next_path).map_err(|e| ConnectError::permission_denied(e.to_string()))?;

        let (kind, type_label, size) = if st.is_dir() {
            (FS_ENTRY_KIND_FOLDER, "文件夹".to_string(), 0u64)
        } else {
            (FS_ENTRY_KIND_FILE, classify_file_type_label(&clean_new), st.len())
        };
        let resp = RenameEntryResponse {
            conflict: false,
            entry: Some(FsEntry {
                name: clean_new,
                path: next_str,
                kind,
                modified_unix_ms: system_time_ms(SystemTime::now()),
                byte_size: size,
                type_label,
                node_id: self.node_id.clone(),
            }),
        };
        if !cmd_id.is_empty() {
            self.dedup_rename.lock().unwrap().put(cmd_id, resp.clone());
        }
        Ok(resp)
    }

    fn upsert_favorite_place(
        &self,
        req: UpsertFavoritePlaceRequest,
    ) -> Result<UpsertFavoritePlaceResponse, ConnectError> {
        let Some(place) = req.place else {
            return Err(ConnectError::invalid_argument("place.path is required"));
        };
        if place.path.trim().is_empty() {
            return Err(ConnectError::invalid_argument("place.path is required"));
        }
        let clean_path = clean_path_str(&place.path);
        let id = if place.id.trim().is_empty() {
            let nanos = SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .map(|d| d.as_nanos())
                .unwrap_or(0);
            format!("fav-{nanos:x}")
        } else {
            place.id.trim().to_string()
        };
        let label = if place.label.trim().is_empty() {
            Path::new(&clean_path)
                .file_name()
                .map(|s| s.to_string_lossy().to_string())
                .unwrap_or_else(|| clean_path.clone())
        } else {
            place.label.trim().to_string()
        };
        let icon = if place.icon.trim().is_empty() {
            "folder".to_string()
        } else {
            place.icon.trim().to_string()
        };
        let entry = PersistedFavoritePlace {
            id: id.clone(),
            label,
            path: clean_path.clone(),
            icon,
        };

        let snapshot = {
            let mut guard = self.fav_mu.lock().unwrap();
            if let Some(pos) = guard
                .iter()
                .position(|p| p.id == id || p.path.eq_ignore_ascii_case(&clean_path))
            {
                guard[pos] = entry;
            } else {
                guard.push(entry);
            }
            guard.clone()
        };
        self.save_favorites(&snapshot).map_err(ConnectError::internal)?;
        let meta = self.get_machine_meta()?;
        Ok(UpsertFavoritePlaceResponse {
            places: meta.places,
        })
    }

    fn delete_favorite_place(
        &self,
        req: DeleteFavoritePlaceRequest,
    ) -> Result<DeleteFavoritePlaceResponse, ConnectError> {
        let pid = req.place_id.trim();
        if pid.is_empty() {
            return Err(ConnectError::invalid_argument("place_id is required"));
        }
        let snapshot = {
            let mut guard = self.fav_mu.lock().unwrap();
            guard.retain(|p| p.id != pid);
            guard.clone()
        };
        self.save_favorites(&snapshot).map_err(ConnectError::internal)?;
        let meta = self.get_machine_meta()?;
        Ok(DeleteFavoritePlaceResponse {
            places: meta.places,
        })
    }

    fn read_file(&self, req: ReadFileRequest) -> Result<ReadFileResponse, ConnectError> {
        let p = req.path.trim();
        if p.is_empty() || !Path::new(p).is_absolute() {
            return Err(ConnectError::invalid_argument(format!(
                "machine-files: an absolute path is required, got {p:?}"
            )));
        }
        let st = match fs::metadata(p) {
            Ok(m) => m,
            Err(e) if e.kind() == io::ErrorKind::NotFound => {
                return Ok(ReadFileResponse {
                    exists: false,
                    ..Default::default()
                });
            }
            Err(e) => return Err(connect_err_from_io(e)),
        };
        if st.is_dir() {
            return Err(ConnectError::failed_precondition(format!(
                "machine-files: {p} is a folder"
            )));
        }
        let size = st.len();
        if size > MAX_INLINE_FILE_BYTES {
            return Ok(ReadFileResponse {
                exists: true,
                kind: MACHINE_FILE_KIND_BINARY,
                byte_size: size,
                too_large: true,
                ..Default::default()
            });
        }
        let data = fs::read(p).map_err(connect_err_from_io)?;
        if let Some(mime) = image_mime(p) {
            let b64 = base64::engine::general_purpose::STANDARD.encode(&data);
            let mut out = ReadFileResponse {
                exists: true,
                kind: MACHINE_FILE_KIND_IMAGE,
                byte_size: size,
                mime: mime.to_string(),
                data_url: format!("data:{mime};base64,{b64}"),
                image_dimensions: sniff_image_dimensions(&data),
                ..Default::default()
            };
            if p.to_ascii_lowercase().ends_with(".svg") && !likely_binary(&data) {
                out.text = normalize_lf(&String::from_utf8_lossy(&data));
            }
            return Ok(out);
        }
        if likely_binary(&data) {
            return Ok(ReadFileResponse {
                exists: true,
                kind: MACHINE_FILE_KIND_BINARY,
                byte_size: size,
                ..Default::default()
            });
        }
        Ok(ReadFileResponse {
            exists: true,
            kind: MACHINE_FILE_KIND_TEXT,
            byte_size: size,
            mime: "text/plain; charset=utf-8".to_string(),
            text: normalize_lf(&String::from_utf8_lossy(&data)),
            ..Default::default()
        })
    }

    fn open_path(&self, req: OpenPathRequest) -> Result<OpenPathResponse, ConnectError> {
        let p = req.path.trim();
        if p.is_empty() || !Path::new(p).is_absolute() {
            return Err(ConnectError::invalid_argument(format!(
                "machine-files: an absolute path is required, got {p:?}"
            )));
        }
        if let Err(e) = fs::metadata(p) {
            if e.kind() == io::ErrorKind::NotFound {
                return Err(ConnectError::not_found(format!(
                    "machine-files: {p} does not exist"
                )));
            }
            return Err(connect_err_from_io(e));
        }
        open_with_system_default(p).map_err(ConnectError::internal)?;
        Ok(OpenPathResponse {})
    }
}

fn connect_err_from_io(e: io::Error) -> ConnectError {
    match e.kind() {
        io::ErrorKind::PermissionDenied => ConnectError::permission_denied(e.to_string()),
        io::ErrorKind::NotFound => ConnectError::not_found(e.to_string()),
        _ => {
            #[cfg(unix)]
            if e.raw_os_error() == Some(20) {
                return ConnectError::failed_precondition(e.to_string());
            }
            #[cfg(windows)]
            if e.raw_os_error() == Some(267) {
                return ConnectError::failed_precondition(e.to_string());
            }
            ConnectError::internal(e.to_string())
        }
    }
}

fn main() {
    let env = Arc::new(PluginEnv::from_process("builtin.machine-files"));
    let app = Arc::new(MachineFilesApp::new(
        env.node_id.clone(),
        env.data_dir.clone(),
    ));
    if let Err(e) = serve_loopback(env, move |req| app.handle(req)) {
        eprintln!("[machine-files] fatal: {e}");
        std::process::exit(1);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::http_server::WireCodec;
    use prost::Message;

    fn temp_dir(tag: &str) -> PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!("vtl-mf-test-{tag}-{nanos}"));
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn leaf_name_validation_blocks_traversal_and_reserved() {
        assert!(validate_leaf_name("normal.txt").is_ok());
        assert!(validate_leaf_name("").is_err());
        assert!(validate_leaf_name("..").is_err());
        assert!(validate_leaf_name("a/b").is_err());
        assert!(validate_leaf_name("CON.txt").is_err());
        assert!(validate_leaf_name("nul").is_err());
        assert!(validate_leaf_name("bad.").is_err());
    }

    #[test]
    fn create_list_rename_read_and_favorites_roundtrip() {
        let root = temp_dir("rt");
        let data_dir = root.join("data");
        let app = MachineFilesApp::new("node-test".to_string(), data_dir.to_string_lossy().to_string());

        // Create + collision + idempotency
        let c1 = app
            .create_directory(CreateDirectoryRequest {
                meta: Some(CommandMeta {
                    command_id: "cmd-1".to_string(),
                    ..Default::default()
                }),
                dir_path: root.to_string_lossy().to_string(),
                name: "新建文件夹".to_string(),
            })
            .unwrap();
        assert_eq!(c1.entry.as_ref().unwrap().name, "新建文件夹");

        let c1_dup = app
            .create_directory(CreateDirectoryRequest {
                meta: Some(CommandMeta {
                    command_id: "cmd-1".to_string(),
                    ..Default::default()
                }),
                dir_path: root.to_string_lossy().to_string(),
                name: "新建文件夹".to_string(),
            })
            .unwrap();
        assert_eq!(c1_dup.entry.as_ref().unwrap().name, "新建文件夹");

        let c2 = app
            .create_directory(CreateDirectoryRequest {
                meta: None,
                dir_path: root.to_string_lossy().to_string(),
                name: "新建文件夹".to_string(),
            })
            .unwrap();
        assert_eq!(c2.entry.as_ref().unwrap().name, "新建文件夹 (2)");

        // Rename + conflict detection
        let r_conflict = app
            .rename_entry(RenameEntryRequest {
                meta: None,
                path: c2.entry.as_ref().unwrap().path.clone(),
                new_name: "新建文件夹".to_string(),
            })
            .unwrap();
        assert!(r_conflict.conflict);

        let r_ok = app
            .rename_entry(RenameEntryRequest {
                meta: None,
                path: c2.entry.as_ref().unwrap().path.clone(),
                new_name: "renamed-dir".to_string(),
            })
            .unwrap();
        assert!(!r_ok.conflict);
        assert_eq!(r_ok.entry.as_ref().unwrap().name, "renamed-dir");

        // List with pagination
        let listed = app
            .list_directory(ListDirectoryRequest {
                target: None,
                path: root.to_string_lossy().to_string(),
                page: Some(PageRequest {
                    cursor: String::new(),
                    limit: 1,
                    ..Default::default()
                }),
            })
            .unwrap();
        assert!(listed.exists);
        assert_eq!(listed.entries.len(), 1);
        assert!(listed.page_meta.as_ref().unwrap().has_more);

        // ReadFile text + LF normalization + PNG dimensions
        let txt_path = root.join("hello.txt");
        fs::write(&txt_path, b"a\r\nb\rc").unwrap();
        let read_txt = app
            .read_file(ReadFileRequest {
                target: None,
                path: txt_path.to_string_lossy().to_string(),
            })
            .unwrap();
        assert!(read_txt.exists);
        assert_eq!(read_txt.kind, MACHINE_FILE_KIND_TEXT);
        assert_eq!(read_txt.text, "a\nb\nc");

        let mut png = vec![0x89, b'P', b'N', b'G', b'\r', b'\n', 0x1a, b'\n'];
        png.extend_from_slice(&[0, 0, 0, 13, b'I', b'H', b'D', b'R']);
        png.extend_from_slice(&320u32.to_be_bytes());
        png.extend_from_slice(&240u32.to_be_bytes());
        let png_path = root.join("shot.png");
        fs::write(&png_path, &png).unwrap();
        let read_img = app
            .read_file(ReadFileRequest {
                target: None,
                path: png_path.to_string_lossy().to_string(),
            })
            .unwrap();
        assert_eq!(read_img.kind, MACHINE_FILE_KIND_IMAGE);
        assert_eq!(read_img.image_dimensions.as_ref().unwrap().width, 320);
        assert_eq!(read_img.image_dimensions.as_ref().unwrap().height, 240);

        // Dual JSON & Protobuf RPC check
        for codec in [WireCodec::Json, WireCodec::Proto] {
            let resp = app.handle(&RawRequest {
                path: format!("{SVC_PREFIX}GetMachineMeta"),
                codec,
                body: Vec::new(),
            });
            assert_eq!(resp.status, 200);
            let meta: GetMachineMetaResponse = match codec {
                WireCodec::Json => serde_json::from_slice(&resp.body).unwrap(),
                WireCodec::Proto => GetMachineMetaResponse::decode(resp.body.as_slice()).unwrap(),
            };
            assert_eq!(meta.node_id, "node-test");
        }

        let _ = fs::remove_dir_all(&root);
    }
}
