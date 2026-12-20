use prost::Message;
use serde::{Deserialize, Deserializer, Serialize, Serializer};

pub const FS_ENTRY_KIND_UNSPECIFIED: i32 = 0;
pub const FS_ENTRY_KIND_FOLDER: i32 = 1;
pub const FS_ENTRY_KIND_FILE: i32 = 2;
pub const FS_ENTRY_KIND_DRIVE: i32 = 3;

pub const PLACE_SECTION_UNSPECIFIED: i32 = 0;
pub const PLACE_SECTION_TOP: i32 = 1;
pub const PLACE_SECTION_QUICK: i32 = 2;
pub const PLACE_SECTION_DRIVES: i32 = 3;

pub const MACHINE_FILE_KIND_UNSPECIFIED: i32 = 0;
pub const MACHINE_FILE_KIND_TEXT: i32 = 1;
pub const MACHINE_FILE_KIND_IMAGE: i32 = 2;
pub const MACHINE_FILE_KIND_BINARY: i32 = 3;

fn is_false(b: &bool) -> bool {
    !*b
}
fn is_zero_u32(v: &u32) -> bool {
    *v == 0
}
fn is_zero_u64(v: &u64) -> bool {
    *v == 0
}
fn is_zero_i32(v: &i32) -> bool {
    *v == 0
}
fn is_zero_i64(v: &i64) -> bool {
    *v == 0
}

mod serde_i64_protojson {
    use super::*;
    pub fn serialize<S: Serializer>(v: &i64, s: S) -> Result<S::Ok, S::Error> {
        s.serialize_str(&v.to_string())
    }
    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<i64, D::Error> {
        let val = serde_json::Value::deserialize(d)?;
        match val {
            serde_json::Value::Number(n) => Ok(n.as_i64().unwrap_or(0)),
            serde_json::Value::String(s) => Ok(s.trim().parse::<i64>().unwrap_or(0)),
            _ => Ok(0),
        }
    }
}

mod serde_u64_protojson {
    use super::*;
    pub fn serialize<S: Serializer>(v: &u64, s: S) -> Result<S::Ok, S::Error> {
        s.serialize_str(&v.to_string())
    }
    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<u64, D::Error> {
        let val = serde_json::Value::deserialize(d)?;
        match val {
            serde_json::Value::Number(n) => Ok(n.as_u64().unwrap_or(0)),
            serde_json::Value::String(s) => Ok(s.trim().parse::<u64>().unwrap_or(0)),
            _ => Ok(0),
        }
    }
}

mod serde_entry_kind {
    use super::*;
    pub fn serialize<S: Serializer>(v: &i32, s: S) -> Result<S::Ok, S::Error> {
        let name = match *v {
            FS_ENTRY_KIND_FOLDER => "FS_ENTRY_KIND_FOLDER",
            FS_ENTRY_KIND_FILE => "FS_ENTRY_KIND_FILE",
            FS_ENTRY_KIND_DRIVE => "FS_ENTRY_KIND_DRIVE",
            _ => "FS_ENTRY_KIND_UNSPECIFIED",
        };
        s.serialize_str(name)
    }
    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<i32, D::Error> {
        let val = serde_json::Value::deserialize(d)?;
        match val {
            serde_json::Value::Number(n) => Ok(n.as_i64().unwrap_or(0) as i32),
            serde_json::Value::String(s) => match s.trim() {
                "FS_ENTRY_KIND_FOLDER" | "1" => Ok(FS_ENTRY_KIND_FOLDER),
                "FS_ENTRY_KIND_FILE" | "2" => Ok(FS_ENTRY_KIND_FILE),
                "FS_ENTRY_KIND_DRIVE" | "3" => Ok(FS_ENTRY_KIND_DRIVE),
                _ => Ok(FS_ENTRY_KIND_UNSPECIFIED),
            },
            _ => Ok(FS_ENTRY_KIND_UNSPECIFIED),
        }
    }
}

mod serde_place_section {
    use super::*;
    pub fn serialize<S: Serializer>(v: &i32, s: S) -> Result<S::Ok, S::Error> {
        let name = match *v {
            PLACE_SECTION_TOP => "PLACE_SECTION_TOP",
            PLACE_SECTION_QUICK => "PLACE_SECTION_QUICK",
            PLACE_SECTION_DRIVES => "PLACE_SECTION_DRIVES",
            _ => "PLACE_SECTION_UNSPECIFIED",
        };
        s.serialize_str(name)
    }
    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<i32, D::Error> {
        let val = serde_json::Value::deserialize(d)?;
        match val {
            serde_json::Value::Number(n) => Ok(n.as_i64().unwrap_or(0) as i32),
            serde_json::Value::String(s) => match s.trim() {
                "PLACE_SECTION_TOP" | "1" => Ok(PLACE_SECTION_TOP),
                "PLACE_SECTION_QUICK" | "2" => Ok(PLACE_SECTION_QUICK),
                "PLACE_SECTION_DRIVES" | "3" => Ok(PLACE_SECTION_DRIVES),
                _ => Ok(PLACE_SECTION_UNSPECIFIED),
            },
            _ => Ok(PLACE_SECTION_UNSPECIFIED),
        }
    }
}

mod serde_file_kind {
    use super::*;
    pub fn serialize<S: Serializer>(v: &i32, s: S) -> Result<S::Ok, S::Error> {
        let name = match *v {
            MACHINE_FILE_KIND_TEXT => "MACHINE_FILE_KIND_TEXT",
            MACHINE_FILE_KIND_IMAGE => "MACHINE_FILE_KIND_IMAGE",
            MACHINE_FILE_KIND_BINARY => "MACHINE_FILE_KIND_BINARY",
            _ => "MACHINE_FILE_KIND_UNSPECIFIED",
        };
        s.serialize_str(name)
    }
    pub fn deserialize<'de, D: Deserializer<'de>>(d: D) -> Result<i32, D::Error> {
        let val = serde_json::Value::deserialize(d)?;
        match val {
            serde_json::Value::Number(n) => Ok(n.as_i64().unwrap_or(0) as i32),
            serde_json::Value::String(s) => match s.trim() {
                "MACHINE_FILE_KIND_TEXT" | "1" => Ok(MACHINE_FILE_KIND_TEXT),
                "MACHINE_FILE_KIND_IMAGE" | "2" => Ok(MACHINE_FILE_KIND_IMAGE),
                "MACHINE_FILE_KIND_BINARY" | "3" => Ok(MACHINE_FILE_KIND_BINARY),
                _ => Ok(MACHINE_FILE_KIND_UNSPECIFIED),
            },
            _ => Ok(MACHINE_FILE_KIND_UNSPECIFIED),
        }
    }
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct NodeTarget {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub node_id: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct PageRequest {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub cursor: String,
    #[prost(uint32, tag = "2")]
    #[serde(skip_serializing_if = "is_zero_u32")]
    pub limit: u32,
    #[prost(int32, tag = "3")]
    #[serde(skip_serializing_if = "is_zero_i32")]
    pub direction: i32,
    #[prost(string, tag = "4")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub around_id: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct PageMeta {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub next_cursor: String,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub prev_cursor: String,
    #[prost(bool, tag = "3")]
    #[serde(skip_serializing_if = "is_false")]
    pub has_more: bool,
    #[prost(bool, tag = "4")]
    #[serde(skip_serializing_if = "is_false")]
    pub has_earlier: bool,
    #[prost(uint64, tag = "5")]
    #[serde(with = "serde_u64_protojson", skip_serializing_if = "is_zero_u64")]
    pub total_count: u64,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct CommandMeta {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub command_id: String,
    #[prost(uint64, tag = "2")]
    #[serde(with = "serde_u64_protojson", skip_serializing_if = "is_zero_u64")]
    pub expected_revision: u64,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub target_node_id: String,
    #[prost(int32, tag = "4")]
    #[serde(skip_serializing_if = "is_zero_i32")]
    pub qos: i32,
    #[prost(int64, tag = "5")]
    #[serde(with = "serde_i64_protojson", skip_serializing_if = "is_zero_i64")]
    pub client_sent_at_unix_ms: i64,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ImageDimensions {
    #[prost(uint32, tag = "1")]
    #[serde(skip_serializing_if = "is_zero_u32")]
    pub width: u32,
    #[prost(uint32, tag = "2")]
    #[serde(skip_serializing_if = "is_zero_u32")]
    pub height: u32,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub format: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct FsPlace {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub id: String,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub label: String,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[prost(string, tag = "4")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub icon: String,
    #[prost(bool, tag = "5")]
    #[serde(skip_serializing_if = "is_false")]
    pub pinned: bool,
    #[prost(int32, tag = "6")]
    #[serde(with = "serde_place_section", skip_serializing_if = "is_zero_i32")]
    pub section: i32,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct FsEntry {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub name: String,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[prost(int32, tag = "3")]
    #[serde(with = "serde_entry_kind", skip_serializing_if = "is_zero_i32")]
    pub kind: i32,
    #[prost(int64, tag = "4")]
    #[serde(with = "serde_i64_protojson", skip_serializing_if = "is_zero_i64")]
    pub modified_unix_ms: i64,
    #[prost(uint64, tag = "5")]
    #[serde(with = "serde_u64_protojson", skip_serializing_if = "is_zero_u64")]
    pub byte_size: u64,
    #[prost(string, tag = "6")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub type_label: String,
    #[prost(string, tag = "7")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub node_id: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct GetMachineMetaRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub target: Option<NodeTarget>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct GetMachineMetaResponse {
    #[prost(string, tag = "1")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub os_arch: String,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub separator: String,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub home_path: String,
    #[prost(string, tag = "4")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub root_path: String,
    #[prost(string, tag = "5")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub root_label: String,
    #[prost(message, repeated, tag = "6")]
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub places: Vec<FsPlace>,
    #[prost(string, tag = "7")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub node_id: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ListDirectoryRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub target: Option<NodeTarget>,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[prost(message, optional, tag = "3")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub page: Option<PageRequest>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ListDirectoryResponse {
    #[prost(bool, tag = "1")]
    #[serde(skip_serializing_if = "is_false")]
    pub exists: bool,
    #[prost(message, optional, tag = "2")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub page_meta: Option<PageMeta>,
    #[prost(message, repeated, tag = "3")]
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub entries: Vec<FsEntry>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct CreateDirectoryRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub meta: Option<CommandMeta>,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub dir_path: String,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub name: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct CreateDirectoryResponse {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub entry: Option<FsEntry>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct RenameEntryRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub meta: Option<CommandMeta>,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub new_name: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct RenameEntryResponse {
    #[prost(bool, tag = "1")]
    #[serde(skip_serializing_if = "is_false")]
    pub conflict: bool,
    #[prost(message, optional, tag = "2")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub entry: Option<FsEntry>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct UpsertFavoritePlaceRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub meta: Option<CommandMeta>,
    #[prost(message, optional, tag = "2")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub place: Option<FsPlace>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct UpsertFavoritePlaceResponse {
    #[prost(message, repeated, tag = "1")]
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub places: Vec<FsPlace>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct DeleteFavoritePlaceRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub meta: Option<CommandMeta>,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub place_id: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct DeleteFavoritePlaceResponse {
    #[prost(message, repeated, tag = "1")]
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub places: Vec<FsPlace>,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ReadFileRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub target: Option<NodeTarget>,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct ReadFileResponse {
    #[prost(bool, tag = "1")]
    #[serde(skip_serializing_if = "is_false")]
    pub exists: bool,
    #[prost(int32, tag = "2")]
    #[serde(with = "serde_file_kind", skip_serializing_if = "is_zero_i32")]
    pub kind: i32,
    #[prost(string, tag = "3")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub text: String,
    #[prost(string, tag = "4")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub data_url: String,
    #[prost(uint64, tag = "5")]
    #[serde(with = "serde_u64_protojson", skip_serializing_if = "is_zero_u64")]
    pub byte_size: u64,
    #[prost(string, tag = "6")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub mime: String,
    #[prost(message, optional, tag = "7")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub image_dimensions: Option<ImageDimensions>,
    #[prost(bool, tag = "8")]
    #[serde(skip_serializing_if = "is_false")]
    pub too_large: bool,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct OpenPathRequest {
    #[prost(message, optional, tag = "1")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub target: Option<NodeTarget>,
    #[prost(string, tag = "2")]
    #[serde(skip_serializing_if = "String::is_empty")]
    pub path: String,
}

#[derive(Clone, PartialEq, Message, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct OpenPathResponse {}
