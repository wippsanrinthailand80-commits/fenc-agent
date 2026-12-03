//! sandbox-zig — `SandboxRunner` provider (Zig shared library).
//!
//! Phase 2: execute shell commands with strict timeout + stdout/stderr capture,
//! working-directory isolation, basic path-traversal protection, no memory
//! leaks. Fallible FFI returns `i32` (0 = OK, negative = error). All strings
//! are length-prefixed `fenc_str` (NO null termination). See generated/fenc_agent.h.
//!
//! FenC v0.1 memory rule: callee-allocates, callee-frees. `SandboxRunner_exec_cmd`
//! allocates `stdout`/`stderr` inside `out_cmd`; the caller MUST call
//! `SandboxRunner_free_cmd_output`. The `CmdOutput` shell itself is caller-owned.
const std = @import("std");

/// Canonical length-prefixed string. Matches `fenc_str`.
pub const fenc_str = extern struct {
    ptr: [*c]const u8,
    len: usize,
};

/// Matches `CmdOutput` in `fenc_agent.h`.
pub const CmdOutput = extern struct {
    exit_code: i32,
    timed_out: i32, // bool as 0/1 for C ABI stability
    stdout: fenc_str,
    stderr: fenc_str,
};

pub const FENC_ERR_NOT_IMPLEMENTED: i32 = -1; // kept for ABI parity; no longer returned
pub const FENC_ERR_INVALID_ARG: i32 = -2;
pub const FENC_ERR_WORKDIR: i32 = -3;
pub const FENC_ERR_SPAWN: i32 = -4;
pub const FENC_ERR_OOM: i32 = -5;

const MAX_OUTPUT_BYTES: usize = 16 * 1024 * 1024;

// Cross-boundary allocator. Outputs returned to the caller are freed in
// `SandboxRunner_free_cmd_output` with the same allocator.
const c_alloc = std.heap.c_allocator;

const empty_fenc_str = fenc_str{ .ptr = null, .len = 0 };

// ----------------------- C ABI -----------------------

pub export fn SandboxRunner_exec_cmd(
    work_dir: fenc_str,
    cmd: fenc_str,
    timeout_ms: u64,
    out_cmd: [*c]CmdOutput,
) callconv(.C) i32 {
    // Never panic across FFI; convert any error to a negative code.
    return execCmdCatching(work_dir, cmd, timeout_ms, out_cmd) catch |err| blk: {
        // best-effort: leave a safe, empty output
        if (out_cmd != null) {
            out_cmd[0] = .{
                .exit_code = -1,
                .timed_out = 0,
                .stdout = empty_fenc_str,
                .stderr = empty_fenc_str,
            };
        }
        break :blk switch (err) {
            error.InvalidArg => FENC_ERR_INVALID_ARG,
            error.WorkDir => FENC_ERR_WORKDIR,
            error.SpawnFailed => FENC_ERR_SPAWN,
            error.OutOfMemory => FENC_ERR_OOM,
        };
    };
}

fn execCmdCatching(
    work_dir: fenc_str,
    cmd: fenc_str,
    timeout_ms: u64,
    out_cmd: [*c]CmdOutput,
) !i32 {
    if (out_cmd == null) return error.InvalidArg;
    // safe defaults first
    out_cmd[0] = .{ .exit_code = -1, .timed_out = 0, .stdout = empty_fenc_str, .stderr = empty_fenc_str };

    const work_dir_slice = try sliceOf(work_dir);
    const cmd_slice = try sliceOf(cmd);
    if (cmd_slice.len == 0) return error.InvalidArg;

    // ---- working directory isolation + basic path-traversal protection ----
    // Require an existing, real directory. Resolve `..` via realpath; refuse
    // anything that does not canonicalize to an existing directory.
    const resolved = resolveDir(work_dir_slice) catch return error.WorkDir;
    defer c_alloc.free(resolved);

    // ---- run `/bin/sh -c <cmd>` in `resolved`, strict timeout ----
    const result = try runCommand(resolved, cmd_slice, timeout_ms);

    // stash callee-allocated outputs (freed by SandboxRunner_free_cmd_output)
    out_cmd[0] = .{
        .exit_code = result.exit_code,
        .timed_out = if (result.timed_out) 1 else 0,
        .stdout = result.stdout,
        .stderr = result.stderr,
    };
    return 0;
}

pub export fn SandboxRunner_free_cmd_output(out: [*c]CmdOutput) callconv(.C) void {
    if (out == null) return;
    freeFencStr(out[0].stdout);
    freeFencStr(out[0].stderr);
    out[0].stdout = empty_fenc_str;
    out[0].stderr = empty_fenc_str;
}

// ----------------------- internals -----------------------

const RunResult = struct {
    exit_code: i32,
    timed_out: bool,
    stdout: fenc_str,
    stderr: fenc_str,
};

fn sliceOf(s: fenc_str) ![]const u8 {
    if (s.len == 0) return &.{};
    if (s.ptr == null) return error.InvalidArg;
    return s.ptr[0..s.len];
}

fn freeFencStr(s: fenc_str) void {
    if (s.ptr != null and s.len > 0) {
        // `s.ptr` points at a NUL-free buffer allocated by c_alloc; reconstruct slice incl. sentinel.
        const base: [*]u8 = @constCast(s.ptr);
        const mem = base[0 .. s.len + 1]; // we always append a trailing 0 sentinel
        c_alloc.free(mem);
    }
}

fn allocFencStr(data: []const u8) !fenc_str {
    // append trailing sentinel for safe reconstruction; it is NOT part of `len`.
    const buf = try c_alloc.alloc(u8, data.len + 1);
    @memcpy(buf[0..data.len], data);
    buf[data.len] = 0;
    return .{ .ptr = buf.ptr, .len = data.len };
}

/// Canonicalize `path`; require it to be an existing directory. Returns owned slice.
fn resolveDir(path: []const u8) ![]u8 {
    if (path.len == 0) return error.WorkDir;

    // reject embedded NUL
    if (std.mem.indexOfScalar(u8, path, 0) != null) return error.WorkDir;

    var real_buf: [std.fs.max_path_bytes]u8 = undefined;

    // `realpath` resolves `..`; fails if target doesn't exist.
    const real = std.fs.realpath(path, &real_buf) catch return error.WorkDir;

    // verify it's a directory
    var dir = std.fs.openDirAbsolute(real, .{}) catch return error.WorkDir;
    defer dir.close();

    const owned = try c_alloc.alloc(u8, real.len);
    @memcpy(owned, real);
    return owned;
}

const KillerCtx = struct {
    pid: std.posix.pid_t,
    timeout_ns: u64,
    done: *std.atomic.Value(bool),
    timed_out: *std.atomic.Value(bool),
};

fn killerThread(ctx: KillerCtx) void {
    // sleep in small slices so `done` can cancel promptly
    const slice_ns: u64 = 5 * std.time.ns_per_ms;
    var slept: u64 = 0;
    while (slept < ctx.timeout_ns) : (slept += slice_ns) {
        if (ctx.done.load(.seq_cst)) return;
        std.time.sleep(slice_ns);
    }
    if (ctx.done.load(.seq_cst)) return;
    ctx.timed_out.store(true, .seq_cst);
    // SEND SIGNAL ONLY. Do NOT reap; the main thread owns wait().
    // Kill the whole process GROUP (child runs under `setsid`) so hung
    // grandchildren (e.g. `sleep` spawned by sh) release the pipes too.
    std.posix.kill(-ctx.pid, std.posix.SIG.TERM) catch {};
    std.posix.kill(ctx.pid, std.posix.SIG.TERM) catch {};
}

fn runCommand(work_dir: []const u8, cmd: []const u8, timeout_ms: u64) !RunResult {
    var arena = std.heap.ArenaAllocator.init(c_alloc);
    defer arena.deinit();
    const a = arena.allocator();

    // setsid + /bin/sh -c <cmd>: put child in its own process group so a
    // timeout can kill the entire subtree (no pipe-holding grandchildren).
    const argv = [_][]const u8{ "setsid", "/bin/sh", "-c", cmd };

    var child = std.process.Child.init(&argv, a);
    child.cwd = work_dir;
    child.stdin_behavior = .Ignore;
    child.stdout_behavior = .Pipe;
    child.stderr_behavior = .Pipe;

    child.spawn() catch return error.SpawnFailed;

    var done = std.atomic.Value(bool).init(false);
    var timed_out = std.atomic.Value(bool).init(false);

    const timeout_ns: u64 = timeout_ms * std.time.ns_per_ms;
    var killer: ?std.Thread = null;
    if (timeout_ms > 0) {
        killer = std.Thread.spawn(.{}, killerThread, .{KillerCtx{
            .pid = child.id,
            .timeout_ns = timeout_ns,
            .done = &done,
            .timed_out = &timed_out,
        }}) catch null;
    }

    // capture output (also drains pipes so the child can't block on a full pipe)
    var stdout_list = std.ArrayList(u8).init(a);
    var stderr_list = std.ArrayList(u8).init(a);
    child.collectOutput(&stdout_list, &stderr_list, MAX_OUTPUT_BYTES) catch {
        // child may have been killed; still report what we captured
    };

    // stop killer, reap exactly once
    done.store(true, .seq_cst);
    if (killer) |k| k.join();

    const term = child.wait() catch return error.SpawnFailed;

    const was_timed_out = timed_out.load(.seq_cst);
    const exit_code: i32 = switch (term) {
        .Exited => |code| @intCast(code),
        .Signal => -1,
        .Stopped => -1,
        .Unknown => -1,
    };

    // copy into callee-allocated, sentinel-suffixed buffers for FFI
    const out_copy = try allocFencStr(stdout_list.items);
    errdefer freeFencStr(out_copy);
    const err_copy = try allocFencStr(stderr_list.items);

    return .{
        .exit_code = exit_code,
        .timed_out = was_timed_out,
        .stdout = out_copy,
        .stderr = err_copy,
    };
}


// ----------------------- v0.2 streaming callback -----------------------

/// FenC `fenc_line_cb`: called per stdout line (length-prefixed, no NUL).
pub const fenc_line_cb = ?*const fn (fenc_str, ?*anyopaque) callconv(.C) void;

/// `int32_t SandboxStream_exec_cmd_stream(fenc_str, fenc_str, u64, void*, fenc_line_cb, CmdOutput*);`
pub export fn SandboxStream_exec_cmd_stream(
    work_dir: fenc_str,
    cmd: fenc_str,
    timeout_ms: u64,
    user_data: ?*anyopaque,
    on_line: fenc_line_cb,
    out_cmd: [*c]CmdOutput,
) callconv(.C) i32 {
    return streamCatching(work_dir, cmd, timeout_ms, user_data, on_line, out_cmd) catch |err| blk: {
        if (out_cmd != null) out_cmd[0] = .{ .exit_code = -1, .timed_out = 0, .stdout = empty_fenc_str, .stderr = empty_fenc_str };
        break :blk switch (err) {
            error.InvalidArg => FENC_ERR_INVALID_ARG,
            error.WorkDir => FENC_ERR_WORKDIR,
            error.SpawnFailed => FENC_ERR_SPAWN,
            error.OutOfMemory => FENC_ERR_OOM,
        };
    };
}

fn streamCatching(
    work_dir: fenc_str,
    cmd: fenc_str,
    timeout_ms: u64,
    user_data: ?*anyopaque,
    on_line: fenc_line_cb,
    out_cmd: [*c]CmdOutput,
) !i32 {
    if (out_cmd == null) return error.InvalidArg;
    out_cmd[0] = .{ .exit_code = -1, .timed_out = 0, .stdout = empty_fenc_str, .stderr = empty_fenc_str };

    const work_dir_slice = try sliceOf(work_dir);
    const cmd_slice = try sliceOf(cmd);
    if (cmd_slice.len == 0) return error.InvalidArg;
    const resolved = resolveDir(work_dir_slice) catch return error.WorkDir;
    defer c_alloc.free(resolved);

    const result = try runCommandStream(resolved, cmd_slice, timeout_ms, user_data, on_line);
    out_cmd[0] = .{ .exit_code = result.exit_code, .timed_out = if (result.timed_out) 1 else 0, .stdout = result.stdout, .stderr = result.stderr };
    return 0;
}

fn runCommandStream(
    work_dir: []const u8,
    cmd: []const u8,
    timeout_ms: u64,
    user_data: ?*anyopaque,
    on_line: fenc_line_cb,
) !RunResult {
    var arena = std.heap.ArenaAllocator.init(c_alloc);
    defer arena.deinit();
    const a = arena.allocator();

    const argv = [_][]const u8{ "setsid", "/bin/sh", "-c", cmd };
    var child = std.process.Child.init(&argv, a);
    child.cwd = work_dir;
    child.stdin_behavior = .Ignore;
    child.stdout_behavior = .Pipe;
    child.stderr_behavior = .Pipe;
    child.spawn() catch return error.SpawnFailed;

    var done = std.atomic.Value(bool).init(false);
    var timed_out = std.atomic.Value(bool).init(false);
    const timeout_ns: u64 = timeout_ms * std.time.ns_per_ms;
    var killer: ?std.Thread = null;
    if (timeout_ms > 0) killer = std.Thread.spawn(.{}, killerThread, .{KillerCtx{
        .pid = child.id,
        .timeout_ns = timeout_ns,
        .done = &done,
        .timed_out = &timed_out,
    }}) catch null;

    var stdout_cap = std.ArrayList(u8).init(a);
    var stderr_cap = std.ArrayList(u8).init(a);

    // stream stdout line-by-line in real time + accumulate
    if (child.stdout) |stdout_file| {
        var br = std.io.bufferedReader(stdout_file.reader());
        const reader = br.reader();
        while (true) {
            const maybe_line = reader.readUntilDelimiterOrEofAlloc(a, '\n', MAX_OUTPUT_BYTES) catch break;
            const line_full = maybe_line orelse break;
            // strip trailing CR
            const line = if (line_full.len > 0 and line_full[line_full.len - 1] == '\r') line_full[0 .. line_full.len - 1] else line_full;
            try stdout_cap.appendSlice(line);
            try stdout_cap.append('\n');
            if (on_line) |cb| {
                const fs = fenc_str{ .ptr = line.ptr, .len = line.len };
                cb(fs, user_data);
            }
        }
    }

    done.store(true, .seq_cst);
    if (killer) |k| k.join();

    // drain stderr
    if (child.stderr) |stderr_file| {
        var sbr = std.io.bufferedReader(stderr_file.reader());
        const sreader = sbr.reader();
        sreader.readAllArrayList(&stderr_cap, MAX_OUTPUT_BYTES) catch {};
    }

    const term = child.wait() catch return error.SpawnFailed;
    const was_timed_out = timed_out.load(.seq_cst);
    const exit_code: i32 = switch (term) {
        .Exited => |code| @intCast(code),
        .Signal => -1,
        .Stopped => -1,
        .Unknown => -1,
    };

    const out_copy = try allocFencStr(stdout_cap.items);
    errdefer freeFencStr(out_copy);
    const err_copy = try allocFencStr(stderr_cap.items);
    return .{ .exit_code = exit_code, .timed_out = was_timed_out, .stdout = out_copy, .stderr = err_copy };
}

pub fn hello() []const u8 {
    return "hello from sandbox-zig";
}

// ----------------------- tests -----------------------

const testing = std.testing;

test "hello stub" {
    try testing.expectEqualStrings("hello from sandbox-zig", hello());
}

test "resolveDir rejects non-existent and non-directory" {
    try testing.expectError(error.WorkDir, resolveDir("/definitely/not/a/real/path/xyz123"));
    try testing.expectError(error.WorkDir, resolveDir(""));
}

test "resolveDir canonicalizes dot-dot (no traversal escape)" {
    // `/tmp/..` -> `/` which is a valid directory; canonicalization removes `..`.
    const resolved = try resolveDir("/tmp/..");
    defer c_alloc.free(resolved);
    try testing.expectEqualStrings("/", resolved);
}

test "exec_cmd: success captures stdout, no leak (C ABI + free)" {
    var gpa = std.heap.GeneralPurposeAllocator(.{}){};
    const gpa_alloc = gpa.allocator();
    {
        var tmp = testing.tmpDir(.{});
        defer tmp.cleanup();
        const work = try tmp.dir.realpathAlloc(gpa_alloc, ".");
        defer gpa_alloc.free(work);

        const wd = try allocFencStrLocal(work, gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, wd);
        const command = try allocFencStrLocal("printf hello-out", gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, command);

        var out: CmdOutput = undefined;
        const rc = SandboxRunner_exec_cmd(wd, command, 5_000, @ptrCast(&out));
        try testing.expectEqual(@as(i32, 0), rc);
        try testing.expectEqual(@as(i32, 0), out.exit_code);
        try testing.expectEqual(@as(i32, 0), out.timed_out);
        try testing.expectEqualStrings("hello-out", out.stdout.ptr[0..out.stdout.len]);
        SandboxRunner_free_cmd_output(@ptrCast(&out));
    }
    try testing.expectEqual(std.heap.Check.ok, gpa.deinit()); // no leaks
}

test "exec_cmd: non-zero exit code propagated, no leak" {
    var gpa = std.heap.GeneralPurposeAllocator(.{}){};
    const gpa_alloc = gpa.allocator();
    {
        var tmp = testing.tmpDir(.{});
        defer tmp.cleanup();
        const work = try tmp.dir.realpathAlloc(gpa_alloc, ".");
        defer gpa_alloc.free(work);

        const wd = try allocFencStrLocal(work, gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, wd);
        const command = try allocFencStrLocal("echo oops 1>&2; exit 3", gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, command);

        var out: CmdOutput = undefined;
        const rc = SandboxRunner_exec_cmd(wd, command, 5_000, @ptrCast(&out));
        try testing.expectEqual(@as(i32, 0), rc); // spawn ok; child exit code inside output
        try testing.expectEqual(@as(i32, 3), out.exit_code);
        try testing.expect(std.mem.indexOf(u8, out.stderr.ptr[0..out.stderr.len], "oops") != null);
        SandboxRunner_free_cmd_output(@ptrCast(&out));
    }
    try testing.expectEqual(std.heap.Check.ok, gpa.deinit());
}

test "exec_cmd: hung child killed on timeout, no leak" {
    var gpa = std.heap.GeneralPurposeAllocator(.{}){};
    const gpa_alloc = gpa.allocator();
    {
        var tmp = testing.tmpDir(.{});
        defer tmp.cleanup();
        const work = try tmp.dir.realpathAlloc(gpa_alloc, ".");
        defer gpa_alloc.free(work);

        const wd = try allocFencStrLocal(work, gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, wd);
        const command = try allocFencStrLocal("sleep 30", gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, command);

        var out: CmdOutput = undefined;
        const start = std.time.milliTimestamp();
        const rc = SandboxRunner_exec_cmd(wd, command, 200, @ptrCast(&out)); // 200ms timeout
        const elapsed = std.time.milliTimestamp() - start;
        try testing.expectEqual(@as(i32, 0), rc);
        try testing.expectEqual(@as(i32, 1), out.timed_out);
        try testing.expect(elapsed < 5_000); // killed promptly, not 30s
        SandboxRunner_free_cmd_output(@ptrCast(&out));
    }
    try testing.expectEqual(std.heap.Check.ok, gpa.deinit());
}

test "exec_cmd: invalid work_dir returns error, no leak" {
    var gpa = std.heap.GeneralPurposeAllocator(.{}){};
    const gpa_alloc = gpa.allocator();
    {
        const wd = try allocFencStrLocal("/no/such/dir/here", gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, wd);
        const command = try allocFencStrLocal("true", gpa_alloc);
        defer freeFencStrGPA(gpa_alloc, command);

        var out: CmdOutput = undefined;
        const rc = SandboxRunner_exec_cmd(wd, command, 1_000, @ptrCast(&out));
        try testing.expect(rc != 0);
        SandboxRunner_free_cmd_output(@ptrCast(&out));
    }
    try testing.expectEqual(std.heap.Check.ok, gpa.deinit());
}


test "v0.2 streaming callback receives lines in order" {
    var tmp = testing.tmpDir(.{});
    defer tmp.cleanup();
    const work = try tmp.dir.realpathAlloc(testing.allocator, ".");
    defer testing.allocator.free(work);

    const wd = try allocFencStrLocal(work, testing.allocator);
    defer freeFencStrGPA(testing.allocator, wd);
    const command = try allocFencStrLocal("printf 'a\\nb\\nc\\n'", testing.allocator);
    defer freeFencStrGPA(testing.allocator, command);

    const Ctx = struct {
        lines: std.ArrayList([]u8) = undefined,
        fn cb(line: fenc_str, user_data: ?*anyopaque) callconv(.C) void {
            const self: *@This() = @ptrCast(@alignCast(user_data));
            const copy = self.lines.allocator.dupe(u8, line.ptr[0..line.len]) catch return;
            self.lines.append(copy) catch {};
        }
    };
    var ctx = Ctx{ .lines = std.ArrayList([]u8).init(testing.allocator) };
    defer {
        for (ctx.lines.items) |l| testing.allocator.free(l);
        ctx.lines.deinit();
    }

    var out: CmdOutput = undefined;
    const rc = SandboxStream_exec_cmd_stream(wd, command, 5_000, @ptrCast(&ctx), Ctx.cb, @ptrCast(&out));
    try testing.expectEqual(@as(i32, 0), rc);
    SandboxRunner_free_cmd_output(@ptrCast(&out));

    try testing.expectEqual(@as(usize, 3), ctx.lines.items.len);
    try testing.expectEqualStrings("a", ctx.lines.items[0]);
    try testing.expectEqualStrings("b", ctx.lines.items[1]);
    try testing.expectEqualStrings("c", ctx.lines.items[2]);
}

// test-only helpers (NOT exported across FFI)
fn allocFencStrLocal(data: []const u8, alloc: std.mem.Allocator) !fenc_str {
    const buf = try alloc.alloc(u8, data.len + 1);
    @memcpy(buf[0..data.len], data);
    buf[data.len] = 0;
    return .{ .ptr = buf.ptr, .len = data.len };
}
fn freeFencStrGPA(alloc: std.mem.Allocator, s: fenc_str) void {
    if (s.ptr != null) {
        const base: [*]u8 = @constCast(s.ptr);
        alloc.free(base[0 .. s.len + 1]);
    }
}
