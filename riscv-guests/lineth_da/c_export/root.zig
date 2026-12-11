//! The conventions of the C ABI of a shared library over the package: the report of a call into
//! the buffer of its caller, the view of a pointer and length as a slice, and the options of the
//! library.

const std = @import("std");

/// The code of the library keeps no per-thread buffer for a signal stack.
pub const std_options: std.Options = .{ .signal_stack_size = null };

/// A call's report into the `buffer` of `capacity` bytes its caller passed: the status it returns
/// and, for a failure, a NUL-terminated message cut to the capacity.
pub fn Report(comptime Status: type) type {
    return struct {
        buffer: ?[*]u8,
        capacity: usize,

        const Self = @This();

        pub fn ok(self: Self) Status {
            return self.write(.ok, "");
        }

        pub fn fail(self: Self, status: Status, comptime format: []const u8, args: anytype) Status {
            var text: [256]u8 = undefined;
            return self.write(status, std.fmt.bufPrint(&text, format, args) catch "message too long");
        }

        fn write(self: Self, status: Status, message: []const u8) Status {
            const buffer = self.buffer orelse return status;
            if (self.capacity == 0) return status;
            const len = @min(message.len, self.capacity - 1);
            @memcpy(buffer[0..len], message[0..len]);
            buffer[len] = 0;
            return status;
        }
    };
}

/// The slice at `ptr` of `len` bytes; an empty slice for a NULL pointer of length zero, else null.
pub fn bytesOf(ptr: ?[*]const u8, len: usize) ?[]const u8 {
    return if (ptr) |p| p[0..len] else if (len == 0) &.{} else null;
}
