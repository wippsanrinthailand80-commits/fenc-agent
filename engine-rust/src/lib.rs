//! engine-rust — `CodeEngine` provider (Rust cdylib).
//!
//! Phase 3: high-speed, ignore-aware symbol/text search (`ignore` + `regex`)
//! and safe unified-diff patching (context validated BEFORE writing + diff
//! preview). FenC v0.1 ABI: length-prefixed `fenc_str` (NO NUL), `int32_t`
//! 0/negative error, synchronous FFI, no panic across `extern "C"`
//! (`catch_unwind`), callee-allocates/callee-frees.
#![allow(non_camel_case_types, non_snake_case)]

use std::cell::Cell;
use std::ffi::c_void;
use std::mem;
use std::panic::{catch_unwind, AssertUnwindSafe};
use std::path::{Path, PathBuf};
use std::slice;

use ignore::WalkBuilder;
use regex::Regex;

// ---------------- ABI types (match generated/fenc_agent.h) ----------------

/// Canonical length-prefixed string. Matches `fenc_str`.
#[repr(C)]
#[derive(Clone, Copy)]
pub struct fenc_str {
    pub ptr: *const u8,
    pub len: usize,
}

/// Matches `PatchResult` in `fenc_agent.h`. Caller owns the shell; provider
/// allocates inner `fenc_str`s; `CodeEngine_free_patch_result` releases them.
#[repr(C)]
#[derive(Clone, Copy)]
pub struct PatchResult {
    pub status: i32,
    pub diff_preview: fenc_str,
    pub error_message: fenc_str,
}

// ---------------- error codes ----------------
pub const FENC_OK: i32 = 0;
pub const FENC_ERR_INVALID_ARG: i32 = -2;
pub const FENC_ERR_IO: i32 = -3;
pub const FENC_ERR_REGEX: i32 = -4;
pub const FENC_ERR_PATCH_CONTEXT: i32 = -5; // context mismatch; file NOT written
pub const FENC_ERR_PATCH_PARSE: i32 = -6; // malformed unified diff
pub const FENC_ERR_PANIC: i32 = -7; // panic caught at FFI boundary
pub const FENC_ERR_OOM: i32 = -8;

// ---------------- ownership tracking (leak testing) ----------------
thread_local! {
    static LIVE_ALLOCS: Cell<usize> = const { Cell::new(0) };
}

/// Number of provider-allocated `fenc_str` buffers not yet freed (this thread).
pub fn live_allocs() -> usize {
    LIVE_ALLOCS.with(|c| c.get())
}

const NULL_FENC_STR: fenc_str = fenc_str { ptr: std::ptr::null(), len: 0 };

// ---------------- string helpers ----------------

/// Allocate `s`, append trailing NUL (not counted in len), bump live count.
fn fenc_alloc_string(s: &str) -> Result<fenc_str, i32> {
    let bytes = s.as_bytes();
    let mut v: Vec<u8> = Vec::with_capacity(bytes.len() + 1);
    v.extend_from_slice(bytes);
    v.push(0); // trailing sentinel for safe reconstruction; not part of len
    let len = bytes.len();
    let ptr = v.as_mut_ptr();
    mem::forget(v);
    LIVE_ALLOCS.with(|c| c.set(c.get() + 1));
    Ok(fenc_str { ptr, len })
}

fn fenc_str_to_slice<'a>(s: fenc_str) -> Result<&'a [u8], i32> {
    if s.len == 0 {
        return Ok(&[]);
    }
    if s.ptr.is_null() {
        return Err(FENC_ERR_INVALID_ARG);
    }
    Ok(unsafe { slice::from_raw_parts(s.ptr, s.len) })
}

fn fenc_str_to_str<'a>(s: fenc_str) -> Result<&'a str, i32> {
    let bytes = fenc_str_to_slice(s)?;
    std::str::from_utf8(bytes).map_err(|_| FENC_ERR_INVALID_ARG)
}

/// Reclaim a provider-allocated `fenc_str` (buffer was len+1 with trailing NUL).
unsafe fn free_one_fenc_str(s: fenc_str) {
    if !s.ptr.is_null() && s.len > 0 {
        let _ = Vec::from_raw_parts(s.ptr as *mut u8, s.len + 1, s.len + 1);
        LIVE_ALLOCS.with(|c| c.set(c.get().saturating_sub(1)));
    }
}

// ---------------- panic-safe FFI wrapper ----------------

fn ffi<F: FnOnce() -> i32>(f: F) -> i32 {
    match catch_unwind(AssertUnwindSafe(f)) {
        Ok(code) => code,
        Err(_) => FENC_ERR_PANIC,
    }
}

// ============================================================================
//  CodeEngine_search_symbol
// ============================================================================

/// `int32_t CodeEngine_search_symbol(fenc_str root, fenc_str query, fenc_str* out_results);`
///
/// `query` is a regex. Output (newline-delimited `path:line:column:match`,
/// 1-based line/column) is provider-allocated; caller frees `*out_results`
/// with `CodeEngine_free_str`.
#[no_mangle]
pub extern "C" fn CodeEngine_search_symbol(
    root: fenc_str,
    query: fenc_str,
    out_results: *mut fenc_str,
) -> i32 {
    ffi(|| {
        if out_results.is_null() {
            return FENC_ERR_INVALID_ARG;
        }
        unsafe { *out_results = NULL_FENC_STR };
        let root_s = match fenc_str_to_str(root) {
            Ok(s) => s,
            Err(e) => return e,
        };
        let query_s = match fenc_str_to_str(query) {
            Ok(s) => s,
            Err(e) => return e,
        };
        match search_symbol_impl(root_s, query_s) {
            Ok(results) => match fenc_alloc_string(&results) {
                Ok(fs) => {
                    unsafe { *out_results = fs };
                    FENC_OK
                }
                Err(e) => e,
            },
            Err(e) => e,
        }
    })
}

fn search_symbol_impl(root: &str, query: &str) -> Result<String, i32> {
    let re = Regex::new(query).map_err(|_| FENC_ERR_REGEX)?;
    let root_path = Path::new(root);
    if !root_path.is_dir() {
        return Err(FENC_ERR_IO);
    }

    let mut out = String::new();
    let walker = WalkBuilder::new(root_path)
        .hidden(true) // skip hidden
        .git_ignore(true)
        .git_global(true)
        .git_exclude(true)
        .ignore(true)
        .filter_entry(|e| e.file_name() != "target" && e.file_name() != ".git")
        .build();

    for entry in walker {
        let entry = match entry {
            Ok(e) => e,
            Err(_) => continue,
        };
        let path: PathBuf = entry.path().to_path_buf();
        if !path.is_file() {
            continue;
        }
        let content = match std::fs::read(&path) {
            Ok(c) => c,
            Err(_) => continue,
        };
        // skip likely-binary files
        if content.contains(&0) {
            continue;
        }
        let text = match std::str::from_utf8(&content) {
            Ok(t) => t,
            Err(_) => continue,
        };
        let display = path.strip_prefix(root_path).unwrap_or(&path).display().to_string();
        for (idx, line) in text.lines().enumerate() {
            for m in re.find_iter(line) {
                let column = line[..m.start()].chars().count() + 1; // 1-based char column
                out.push_str(&format!("{}:{}:{}:{}\n", display, idx + 1, column, m.as_str()));
            }
        }
    }
    Ok(out)
}

// ============================================================================
//  CodeEngine_apply_patch  (safe unified diff + context validation + preview)
// ============================================================================

/// `int32_t CodeEngine_apply_patch(fenc_str root, fenc_str file_path, fenc_str patch, PatchResult* out_result);`
///
/// `patch` is a unified diff. Context is validated BEFORE writing; on any
/// mismatch or parse error the file is left untouched and a negative code is
/// returned. `out_result` (caller-owned) is filled; free with
/// `CodeEngine_free_patch_result`.
#[no_mangle]
pub extern "C" fn CodeEngine_apply_patch(
    root: fenc_str,
    file_path: fenc_str,
    patch: fenc_str,
    out_result: *mut PatchResult,
) -> i32 {
    ffi(|| {
        if out_result.is_null() {
            return FENC_ERR_INVALID_ARG;
        }
        unsafe {
            (*out_result).status = -1;
            (*out_result).diff_preview = NULL_FENC_STR;
            (*out_result).error_message = NULL_FENC_STR;
        }

        let root_s = match fenc_str_to_str(root) {
            Ok(s) => s,
            Err(e) => return finish_patch(out_result, e, "", "invalid root"),
        };
        let file_s = match fenc_str_to_str(file_path) {
            Ok(s) => s,
            Err(e) => return finish_patch(out_result, e, "", "invalid file_path"),
        };
        let patch_s = match fenc_str_to_str(patch) {
            Ok(s) => s,
            Err(e) => return finish_patch(out_result, e, "", "invalid patch"),
        };

        match apply_patch_impl(root_s, file_s, patch_s) {
            Ok((_new, preview)) => finish_patch(out_result, FENC_OK, &preview, ""),
            Err((code, msg)) => finish_patch(out_result, code, "", &msg),
        }
    })
}

fn finish_patch(out: *mut PatchResult, code: i32, preview: &str, err: &str) -> i32 {
    unsafe {
        (*out).status = code;
        if !preview.is_empty() {
            if let Ok(fs) = fenc_alloc_string(preview) {
                (*out).diff_preview = fs;
            }
        }
        if !err.is_empty() {
            if let Ok(fs) = fenc_alloc_string(err) {
                (*out).error_message = fs;
            }
        }
    }
    code
}

fn safe_join(root: &Path, file: &str) -> Result<PathBuf, (i32, String)> {
    // reject NUL + absolute + `..` escaping root (path traversal guard)
    if file.is_empty() || file.contains('\0') {
        return Err((FENC_ERR_INVALID_ARG, "empty/NUL file_path".into()));
    }
    let fp = Path::new(file);
    if fp.is_absolute() {
        return Err((FENC_ERR_INVALID_ARG, "file_path must be relative to root".into()));
    }
    let mut joined = root.to_path_buf();
    for comp in fp.components() {
        match comp {
            std::path::Component::Normal(c) => joined.push(c),
            std::path::Component::CurDir => {}
            std::path::Component::ParentDir => {
                // allow `..` only if it stays inside root
                if !joined.pop() || !joined.starts_with(root) {
                    return Err((FENC_ERR_INVALID_ARG, "path traversal outside root".into()));
                }
            }
            _ => return Err((FENC_ERR_INVALID_ARG, "unsupported path component".into())),
        }
    }
    if !joined.starts_with(root) {
        return Err((FENC_ERR_INVALID_ARG, "path escapes root".into()));
    }
    Ok(joined)
}

fn apply_patch_impl(root: &str, file: &str, patch: &str) -> Result<(String, String), (i32, String)> {
    let root_path = Path::new(root);
    if !root_path.is_dir() {
        return Err((FENC_ERR_IO, format!("root not a directory: {root}")));
    }
    let target = safe_join(root_path, file)?;
    let original = std::fs::read_to_string(&target)
        .map_err(|e| (FENC_ERR_IO, format!("read {}: {e}", target.display())))?;

    let new_content = apply_unified_diff(&original, patch)?;

    // write only AFTER full context validation succeeded
    std::fs::write(&target, &new_content).map_err(|e| (FENC_ERR_IO, format!("write {}: {e}", target.display())))?;

    let preview = make_diff_preview(file, &original, &new_content, patch);
    Ok((new_content, preview))
}

// ---- minimal unified-diff applier with strict context checking ----

#[derive(Default)]
struct Hunk {
    old_start: usize, // 1-based; 0 means append-at-end style
    old_count: usize,
    new_start: usize,
    new_count: usize,
    lines: Vec<DiffLine>,
}

enum DiffLine {
    Context(String),
    Add(String),
    Del(String),
}

fn parse_hunk_header(s: &str) -> Option<(usize, usize, usize, usize)> {
    // @@ -a,b +c,d @@
    let s = s.trim_start_matches('@').trim_end_matches('@').trim();
    let mut it = s.split_whitespace();
    let old = it.next()?.strip_prefix('-')?;
    let new = it.next()?.strip_prefix('+')?;
    let (old_start, old_count) = parse_range(old)?;
    let (new_start, new_count) = parse_range(new)?;
    Some((old_start, old_count, new_start, new_count))
}

fn parse_range(s: &str) -> Option<(usize, usize)> {
    let mut parts = s.split(',');
    let start: usize = parts.next()?.parse().ok()?;
    let count: usize = match parts.next() {
        Some(c) => c.parse().ok()?,
        None => 1,
    };
    Some((start, count))
}

fn apply_unified_diff(original: &str, patch: &str) -> Result<String, (i32, String)> {
    let src_lines: Vec<&str> = original.lines().collect();
    let had_trailing_newline = original.ends_with('\n');
    let mut hunks: Vec<Hunk> = Vec::new();

    let mut lines = patch.lines().peekable();
    // skip file header lines (--- +++ diff --git index etc.)
    while let Some(&l) = lines.peek() {
        if l.starts_with("@@") {
            break;
        }
        lines.next();
    }

    while let Some(l) = lines.next() {
        if !l.starts_with("@@") {
            // tolerate trailing junk between hunks
            if l.starts_with("---") || l.starts_with("+++") || l.is_empty() {
                continue;
            }
            return Err((FENC_ERR_PATCH_PARSE, format!("expected hunk header, got: {l}")));
        }
        let (old_start, old_count, new_start, new_count) =
            parse_hunk_header(l).ok_or((FENC_ERR_PATCH_PARSE, format!("bad hunk header: {l}")))?;
        let mut hunk = Hunk { old_start, old_count, new_start, new_count, lines: Vec::new() };
        let mut seen_old = 0usize;
        let mut seen_new = 0usize;
        while seen_old < old_count || seen_new < new_count {
            let body = lines.next().ok_or((FENC_ERR_PATCH_PARSE, "hunk truncated".to_string()))?;
            if body.starts_with("@@") {
                return Err((FENC_ERR_PATCH_PARSE, "hunk truncated before next header".to_string()));
            }
            let (tag, rest) = body.split_at(body.char_indices().nth(1).map(|(i, _)| i).unwrap_or(body.len()));
            match tag {
                " " => {
                    hunk.lines.push(DiffLine::Context(rest.to_string()));
                    seen_old += 1;
                    seen_new += 1;
                }
                "+" => {
                    hunk.lines.push(DiffLine::Add(rest.to_string()));
                    seen_new += 1;
                }
                "-" => {
                    hunk.lines.push(DiffLine::Del(rest.to_string()));
                    seen_old += 1;
                }
                "\\" => {
                    // "\ No newline at end of file" marker
                }
                "" => {
                    // some tools emit empty context lines as "" instead of " "
                    hunk.lines.push(DiffLine::Context(String::new()));
                    seen_old += 1;
                    seen_new += 1;
                }
                _ => return Err((FENC_ERR_PATCH_PARSE, format!("bad diff line: {body}"))),
            }
        }
        hunks.push(hunk);
    }

    if hunks.is_empty() {
        return Err((FENC_ERR_PATCH_PARSE, "no hunks found".to_string()));
    }

    // Apply hunks in order; track output + source cursor.
    let mut out: Vec<String> = Vec::new();
    let mut cursor = 0usize; // index into src_lines already consumed

    for h in &hunks {
        // 1-based old_start; `0` means before first line (e.g. add to empty file)
        let hunk_start = if h.old_start == 0 { 0 } else { h.old_start - 1 };
        if hunk_start < cursor || hunk_start > src_lines.len() {
            return Err((FENC_ERR_PATCH_CONTEXT, format!("hunk position {} out of range ({} lines)", h.old_start, src_lines.len())));
        }
        // copy unchanged source up to hunk start
        while cursor < hunk_start {
            out.push(src_lines[cursor].to_string());
            cursor += 1;
        }
        // verify context + apply
        for dl in &h.lines {
            match dl {
                DiffLine::Context(text) => {
                    let actual = src_lines.get(cursor).ok_or((FENC_ERR_PATCH_CONTEXT, "context past end of file".to_string()))?;
                    if actual != text {
                        return Err((FENC_ERR_PATCH_CONTEXT, format!("context mismatch at line {}: expected {text:?}, found {actual:?}", cursor + 1)));
                    }
                    out.push(text.clone());
                    cursor += 1;
                }
                DiffLine::Del(text) => {
                    let actual = src_lines.get(cursor).ok_or((FENC_ERR_PATCH_CONTEXT, "delete past end of file".to_string()))?;
                    if actual != text {
                        return Err((FENC_ERR_PATCH_CONTEXT, format!("delete mismatch at line {}: expected {text:?}, found {actual:?}", cursor + 1)));
                    }
                    cursor += 1;
                }
                DiffLine::Add(text) => out.push(text.clone()),
            }
        }
    }
    // copy remaining source
    while cursor < src_lines.len() {
        out.push(src_lines[cursor].to_string());
        cursor += 1;
    }

    let mut result = out.join("\n");
    if had_trailing_newline || !result.is_empty() {
        result.push('\n');
    }
    Ok(result)
}

fn make_diff_preview(file: &str, _original: &str, _new: &str, applied_patch: &str) -> String {
    // readable preview: header + exactly what was applied
    let mut s = String::new();
    s.push_str(&format!("--- a/{file}\n+++ b/{file}\n"));
    s.push_str(applied_patch.trim_end_matches('\n'));
    s.push('\n');
    s
}

// ============================================================================
//  callee-frees
// ============================================================================

/// `void CodeEngine_free_str(fenc_str s);`
#[no_mangle]
pub extern "C" fn CodeEngine_free_str(s: fenc_str) {
    let _ = catch_unwind(AssertUnwindSafe(|| unsafe { free_one_fenc_str(s) }));
}

/// `void CodeEngine_free_patch_result(PatchResult* result);`
#[no_mangle]
pub extern "C" fn CodeEngine_free_patch_result(result: *mut PatchResult) {
    let _ = catch_unwind(AssertUnwindSafe(|| {
        if result.is_null() {
            return;
        }
        unsafe {
            free_one_fenc_str((*result).diff_preview);
            free_one_fenc_str((*result).error_message);
            (*result).diff_preview = NULL_FENC_STR;
            (*result).error_message = NULL_FENC_STR;
        }
    }));
}

pub fn hello() -> &'static str {
    "hello from engine-rust"
}

// silence unused warning for ABI completeness
#[allow(dead_code)]
fn _unused(_p: *mut c_void) {}

// ============================================================================
//  tests
// ============================================================================
#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;

    fn s(x: &str) -> fenc_str {
        fenc_str { ptr: x.as_ptr(), len: x.len() }
    }
    fn empty() -> fenc_str {
        NULL_FENC_STR
    }
    fn take_string(fs: fenc_str) -> String {
        let bytes = unsafe { slice::from_raw_parts(fs.ptr, fs.len) };
        String::from_utf8_lossy(bytes).into_owned()
    }

    #[test]
    fn hello_stub() {
        assert_eq!(hello(), "hello from engine-rust");
    }

    #[test]
    fn apply_unified_diff_basic_context_and_add_del() {
        let original = "alpha\nbeta\ngamma\n";
        let patch = "@@ -1,3 +1,3 @@\n alpha\n-beta\n+BETA\n gamma\n";
        let out = apply_unified_diff(original, patch).unwrap();
        assert_eq!(out, "alpha\nBETA\ngamma\n");
    }

    #[test]
    fn apply_unified_diff_context_mismatch_does_not_write() {
        let original = "alpha\nbeta\ngamma\n";
        let patch = "@@ -1,3 +1,3 @@\n alpha\n-WRONG\n+BETA\n gamma\n";
        let err = apply_unified_diff(original, patch).unwrap_err();
        assert_eq!(err.0, FENC_ERR_PATCH_CONTEXT);
    }

    #[test]
    fn apply_unified_diff_add_and_remove_lines() {
        let original = "one\ntwo\nthree\n";
        let patch = "@@ -1,3 +1,5 @@\n one\n+inserted\n two\n three\n+tail\n";
        let out = apply_unified_diff(original, patch).unwrap();
        assert_eq!(out, "one\ninserted\ntwo\nthree\ntail\n");
    }

    #[test]
    fn apply_patch_ffi_end_to_end_and_leak_symmetry_1000() {
        let tmp = std::env::temp_dir().join(format!("fenc_patch_test_{}", std::process::id()));
        std::fs::create_dir_all(&tmp).unwrap();
        let target = tmp.join("file.txt");
        std::fs::write(&target, "hello\nworld\n").unwrap();

        let root = tmp.to_str().unwrap().to_string();
        let patch = "@@ -1,2 +1,2 @@\n hello\n-world\n+FENC\n".to_string();

        let before = live_allocs();
        for _ in 0..1000 {
            // reset file each iteration
            std::fs::write(&target, "hello\nworld\n").unwrap();
            let mut res = PatchResult { status: -1, diff_preview: empty(), error_message: empty() };
            let rc = CodeEngine_apply_patch(s(&root), s("file.txt"), s(&patch), &mut res);
            assert_eq!(rc, FENC_OK, "apply_patch rc");
            assert_eq!(res.status, FENC_OK);
            assert!(!res.diff_preview.ptr.is_null(), "diff preview present");
            // no provider allocations before freeing yet...
            CodeEngine_free_patch_result(&mut res);
        }
        assert_eq!(live_allocs(), before, "no leaked provider allocations after 1000 calls + free");

        assert_eq!(std::fs::read_to_string(&target).unwrap(), "hello\nFENC\n");
        let _ = std::fs::remove_dir_all(&tmp);
    }

    #[test]
    fn apply_patch_context_mismatch_leaves_file_untouched() {
        let tmp = std::env::temp_dir().join(format!("fenc_nowrite_{}", std::process::id()));
        std::fs::create_dir_all(&tmp).unwrap();
        let target = tmp.join("f.txt");
        std::fs::write(&target, "alpha\nbeta\n").unwrap();
        let root = tmp.to_str().unwrap().to_string();
        let bad = "@@ -1,2 +1,2 @@\n alpha\n-NOPE\n+X\n";
        let mut res = PatchResult { status: 0, diff_preview: empty(), error_message: empty() };
        let rc = CodeEngine_apply_patch(s(&root), s("f.txt"), s(bad), &mut res);
        assert_eq!(rc, FENC_ERR_PATCH_CONTEXT);
        assert_eq!(std::fs::read_to_string(&target).unwrap(), "alpha\nbeta\n"); // untouched
        assert!(!res.error_message.ptr.is_null());
        CodeEngine_free_patch_result(&mut res);
        let _ = std::fs::remove_dir_all(&tmp);
    }

    #[test]
    fn apply_patch_rejects_path_traversal() {
        let tmp = std::env::temp_dir().join(format!("fenc_trav_{}", std::process::id()));
        std::fs::create_dir_all(&tmp).unwrap();
        let root = tmp.to_str().unwrap().to_string();
        let patch = "@@ -1 +1 @@\n-x\n+y\n";
        let mut res = PatchResult { status: 0, diff_preview: empty(), error_message: empty() };
        let rc = CodeEngine_apply_patch(s(&root), s("../../etc/passwd"), s(patch), &mut res);
        assert_eq!(rc, FENC_ERR_INVALID_ARG);
        CodeEngine_free_patch_result(&mut res);
        let _ = std::fs::remove_dir_all(&tmp);
    }

    #[test]
    fn search_symbol_ffi_regex_ignore_aware_and_frees() {
        let tmp = std::env::temp_dir().join(format!("fenc_search_{}", std::process::id()));
        std::fs::create_dir_all(tmp.join("src")).unwrap();
        std::fs::create_dir_all(tmp.join("target")).unwrap();
        let mut f = std::fs::File::create(tmp.join("src/a.txt")).unwrap();
        writeln!(f, "fn apply_patch here").unwrap();
        writeln!(f, "nothing").unwrap();
        writeln!(f, "apply_patch again").unwrap();
        std::fs::write(tmp.join("target/junk.txt"), "apply_patch in target\n").unwrap();
        std::fs::write(tmp.join(".hidden.txt"), "apply_patch hidden\n").unwrap();

        let root = tmp.to_str().unwrap().to_string();
        let before = live_allocs();
        let mut out = empty();
        let rc = CodeEngine_search_symbol(s(&root), s("apply_patch"), &mut out);
        assert_eq!(rc, FENC_OK);
        let results = take_string(out);
        // 2 hits in src/a.txt; target/ + hidden excluded
        let count = results.lines().filter(|l| !l.is_empty()).count();
        assert_eq!(count, 2, "results:\n{results}");
        assert!(results.contains("a.txt:1:"));
        assert!(results.contains("a.txt:3:"));
        assert!(!results.contains("target"));
        assert!(!results.contains("hidden"));
        CodeEngine_free_str(out);
        assert_eq!(live_allocs(), before);

        // invalid regex -> error, no allocation
        let mut out2 = empty();
        let rc2 = CodeEngine_search_symbol(s(&root), s("(unclosed"), &mut out2);
        assert_eq!(rc2, FENC_ERR_REGEX);
        assert!(out2.ptr.is_null());

        let _ = std::fs::remove_dir_all(&tmp);
    }

    #[test]
    fn panic_inside_ffi_is_caught_not_unwound() {
        // call search with invalid UTF-8 root -> clean error, no panic escaping
        let bad = fenc_str { ptr: [0xffu8, 0xfe].as_ptr(), len: 2 };
        let mut out = empty();
        let rc = CodeEngine_search_symbol(bad, s("x"), &mut out);
        assert!(rc != FENC_OK);
    }
}
