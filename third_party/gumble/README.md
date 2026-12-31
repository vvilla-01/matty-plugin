# gumble, patched

The Go library for Mumble's protocol that the plugin's connections to the voice server are built on.
It is [layeh.com/gumble](https://github.com/layeh/gumble) at commit `d1df60a3cc14` (5 December 2022,
the module version `v0.0.0-20221205141517-d1df60a3cc14`), under the Mozilla Public License 2.0
(`LICENSE`). Nobody maintains it any more, so its faults are mended here, and the plugin's `go.mod`
points at this copy with a `replace`. The changes are under the same licence.

Only what the plugin uses is here: `gumble`, with `MumbleProto` (whose own licence is beside it) and
`varint`, and from `gumbleutil` the `Listener`. Left out are the rest of `gumbleutil`, the audio
codec, player and OpenAL packages, the examples, and the script that generated
`MumbleProto/Mumble.pb.go`.

`make check-server` vets this copy and runs its tests. `go test -fuzz FuzzMessages ./gumble`, here,
hands a client messages of every kind for as long as you let it.

## What is changed

A message that goes wrong costs at most the connection it came on.
Every changed file says what it makes sure of where it does it:

- `gumble/fault.go` is new: a message is handled so that a fault in it ends that connection as an error
  (`PanicError`, on `DisconnectEvent.Err` or as the dial's error), and what the client keeps of what the
  server says is bounded (`maxState`, `ErrStateTooLarge`).
- `gumble/handlers.go` and `gumble/client.go`: every change to the client's data lets go of the lock
  however it ends, fields a message left out are read as empty, lists nobody asked for are not read, and
  the end of a connection ends everything that waits on it, a dial included.
- `gumble/conn.go`: room for a packet is made as it arrives, and a write has `Conn.Timeout` to go out.
- `gumble/varint`, and voice packets in `gumble/handlers.go`: lengths and numbers are held to what they can
  be, and a stream of sound ends with the user it came from.
- A user or channel that has gone keeps its client, so somebody who still holds it can ask it.
- `MumbleProto/Mumble.pb.go` is made anew from the `Mumble.proto` of Mumble 1.5.939, and with it the library that
  reads and writes the messages is Google's current one, `google.golang.org/protobuf`, in place of
  `github.com/golang/protobuf`, which Google has given up. What Mumble added since is there, and nothing else
  differs but one name: the version number of old is `VersionV1`, as Mumble calls it now.
- The files are formatted with today's gofmt.

`Mumble.pb.go` is made with protoc and protoc-gen-go v1.36.12, from `src/Mumble.proto` of Mumble's source:

    protoc --go_out=. --go_opt=paths=source_relative \
      --go_opt=MMumble.proto=layeh.com/gumble/gumble/MumbleProto Mumble.proto
