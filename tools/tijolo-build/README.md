# tijolo

*Tijolo* (Portuguese for "brick") is a build orchestration utility for projects that
mix languages and platforms.

It is being built here, as part of cross-platform-research, because the sample apps
this repository is aiming for need to orchestrate the builds of several languages and
platforms: a shared core, native clients, and servers. Rather than collecting that into
ad hoc scripts, we want to explore what a purpose-built orchestrator looks like.

**This is early research.** This directory starts with just this README, and nothing
here is a stable interface. See the [project status](../../README.md#project-status) of
the repository.

## Goals

These are the starting goals and are subject to change:

- **Reuse the existing build tooling of each target language whenever possible.**
  Orchestrate the native tools instead of replacing them, so IDEs, the usual command
  line workflows and AI agents keep working as they normally do.
- **Self-bootstrapping.** It should be easy for humans and AI agents to get going in a
  fresh checkout of a repository.
- **Caching of build assets and tests.** Reproducible builds are a stretch goal, since
  they make for much better caching properties.

## Prior art

- **[Bazel](https://bazel.build)** is the main source of inspiration, in particular its
  ideas around hermetic, cacheable build steps and content-addressed outputs. This list
  will grow as the research goes on.

### Why not just use Bazel?

Bazel is a great fit for many projects, but it comes with a major trade-off: it requires
taking over the whole build, replacing the native build with its own rules, and it
sometimes doesn't interact well with platform-specific build tooling. We want to develop
on multiple platforms using each platform's own tooling (for example Xcode, Gradle and
the usual web and server toolchains), so we want to explore whether a build orchestrator
can play nicer with the native tooling of each platform, while keeping the benefits of
caching and reproducibility where we can.

## Building and testing

From this directory:

```
go build ./cmd/tj    # builds the tj binary
go test ./...        # runs the tests
```

## Using it

`tj` reads `tijolo-build.yml` in the current directory and runs its targets in the order
of the file, stopping at the first one that fails. For now there is one kind of target,
`exec`, which runs a shell command:

```yaml
targets:
  - name: copy
    kind: exec
    inputs: [a]          # files and directories of the project the command needs
    command: cp a b
    outputs: [b]         # what the command must create
    env: [TZ, MODE=fast] # the environment the command sees (optional)
```

The command does not run in the project directory. `tj` makes a private temporary directory
(`<temp>/tj-<random>/worktree`), copies the declared `inputs` into it, runs the command there
and, if it succeeds, puts the declared `outputs` in the store and writes them from there to
`tj-out/<target>/` in the project (replacing what an earlier run left there, and leaving it alone if
keeping them fails).
The command therefore sees only its inputs, and only the environment its `env` lists: `NAME` takes
the value `NAME` has in the environment of `tj` (and is left out when it has none), and
`NAME=value` sets it. Without `env` the command sees an empty environment (the shell then uses its
own default `PATH`); list `PATH` to give it the one of `tj`.
The project directory is not changed except for `tj-out`, which ignores itself: `tj` puts a
`.gitignore` containing `*` in it when it creates it (unless there is one already), so git never
shows the outputs. A declared input that does not
exist, or a declared output that the command did not create, is an error. Paths are
relative to the project (inputs) or to the directory the command runs in (outputs), use
forward slashes and cannot leave them. A path inside another path listed in the same field
(`src` and `src/x.txt` in `inputs`, `dist` and `dist/all.txt` in `outputs`) gives its file once.
Two targets that bring the same path with `:name` are an error. Different targets cannot collide
on their outputs: each has its own worktree and its own `tj-out/<target>/`. Symlinks are not
supported yet, and the outputs of a target are used through `:name`, not through a path
(`inputs` cannot be under `tj-out`). A `:name` brings the files the target made in this run,
not whatever `tj-out/<name>` holds at that moment.

The outputs are put together in `tj-out/.tmp/<target>.d` and then renamed to `tj-out/<target>`, with
a lock on `tj-out/.tmp/<target>` held meanwhile, so that two `tj` processes that build the same
target take turns (a `tj` that is interrupted while it waits stops). What a killed `tj` leaves in
`tj-out/.tmp` is removed by a later build (once it is a minute old), and a build that waits for a
lock says so on stderr. This needs a file system with file locks (`flock`) for the project
directory: on one without them (some network file systems, and Windows for now) building a target
that has outputs fails, and says so.

A target can use the outputs of another one: an input written `:name` is all the outputs of
the target `name`, and they appear in the worktree at their own relative paths. `tj` runs the
targets in the order of the file, each one preceded by the targets it uses (taken in the order
its inputs list them), so the order depends only on the file. A reference to a target that does
not exist or declares no outputs, a dependency cycle, and two inputs that provide the same path
are errors:

```yaml
targets:
  - name: count
    kind: exec
    inputs: [":upper"]            # upper.txt, made by the target upper
    command: wc -c < upper.txt > count.txt
    outputs: [count.txt]
  - name: upper                   # runs first, although it is listed second
    kind: exec
    inputs: [words.txt]
    command: tr a-z A-Z < words.txt > upper.txt
    outputs: [upper.txt]
```

A `fileset` target runs nothing: it names files of the project, so that several targets can
share one list of sources. `include` lists files and directories of the project (the paths an
`exec` target can use as inputs), and patterns of files. The files are read when the target runs,
nothing is copied to `tj-out`, and the targets that list it as `:name` among their inputs get the
files at their own relative paths:

```yaml
targets:
  - name: sources
    kind: fileset
    include: [cmd, "internal/**/*.go", go.mod]
    exclude: ["**/*_test.go", internal/store]
  - name: vet
    kind: exec
    inputs: [":sources"]
    command: go vet ./...
```

An entry with `*`, `?`, `[` or `{` is a pattern, written as in
[doublestar](https://github.com/bmatcuk/doublestar): `*` and `?` stay inside one name, `[abc]` is
a set, `{a,b}` is a choice (no `/` can be inside a set or a choice), and `**` as a whole name stands for any number
of directories, none included, so `internal/**/*.go` is every Go file under `internal`. An entry that
matches a directory names everything in it. The tree is read once, and only the directories where an
entry can still match are entered, so `internal/store/**/*.go` reads only `internal/store`. A file
that two entries reach is in the set once, also when one is a directory and the other a pattern
inside it. Nothing is taken from `tj-out` at the top of the project, or from a directory named
`.git`. A path that is not in the project is an error, and so is a path that goes through a symlink;
a pattern that matches no file is not an error (the set is just smaller).

`exclude` takes paths and patterns, written the same way and checked the same way (relative paths
of the project, no labels, none listed twice), except that an entry may be under `tj-out`. It
leaves out the files its entries match, and a directory that an entry matches is not entered. It
takes away from what `include` names, so an `exclude` that takes all of it leaves an empty set, and
it is not an error.

A `fetch` target downloads a file: the bytes of `url` (`http` or `https`) must have the `sha256`
(64 hexadecimal digits), and they are kept as the file `path`, an executable when `executable` is
true. The targets that list it as `:name` among their inputs get the file at that path, and nothing
is copied to `tj-out`. What was fetched is known by the digest, the path and the executable bit, not
by the URL: a run that has the file already downloads nothing, whichever URL the target has now. A
download that was cut off is continued by the next run (with a range request, when the server gives
ranges), and a body with another digest is an error. `tj` says on standard error when it downloads
(`tj: target protoc: downloading https://...`), and an address never has its password in what `tj`
writes. Two `tj` processes that need the same file take turns, so that the second one finds it:

```yaml
targets:
  - name: protoc
    kind: fetch
    url: https://example.com/protoc-25.1
    sha256: 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
    path: bin/protoc
    executable: true
  - name: gen
    kind: exec
    inputs: [":protoc", api.proto]
    command: bin/protoc --version > version.txt
    outputs: [version.txt]
```

The file is checked strictly, and a mistake is reported where it is: syntax errors and unknown fields with their line, the other checks with the name of the target (or its position in the list):

- unknown fields (at the top level and in a target), a missing or unknown `kind` (the
  message lists the known kinds), an `exec` target without a `command`, a `fileset` target
  without `include`, a `fetch` target without an `http` or `https` `url`, a `sha256` of 64
  hexadecimal digits, or a `path`, and an `include` or `exclude` entry that is not a valid pattern
  are errors;
- a target needs a `name` made of letters, digits, `-` and `_` (not starting with `-`), which cannot be used twice;
- the file holds a single YAML document.

YAML anchors, aliases and merge keys work, so settings can be repeated across targets:

```yaml
targets:
  - &base {name: a, kind: exec, command: one}
  - {<<: *base, name: b}
```

The output of a command is shown as it is written, each line starting with the name of the
target (`app | compiling...`), on the same stream (standard output or standard error) the command
wrote it to. A last line without a newline gets one, and a line longer than 64 KiB is
shown in pieces.

## Command line

```
tj build [--keep] [--no-cache | --check-determinism] [:target ...]
                                   build the targets, with the targets they use (all of them by default)
tj resolve :target[:/path]         build the target, with the targets it uses, and print the key of its outputs,
                                   or of one file of them
tj list                            list the targets, in the order they run in
tj help                            print the usage
```

`tj` with no arguments is the same as `tj build`.

`tj build :app` runs `app` and, before it, the targets whose outputs it uses, in the same order
as a full build; the other targets do not run. A target is written `:name`, so that it reads the
same as a reference in `inputs`. A mistake on the command line (an unknown target or command, a
name without the colon, an option) prints the usage and exits with code 2; a build that fails
exits with 1.

Each action runs in a directory of its own, and the whole run is in one directory:
`<temp>/tj-<uid>/runs/<random>/<n>/worktree`, with the actions numbered 1, 2, 3 in the order they
run and a `<n>/worktree.json` that says which target each one is for. The `tj-<uid>` directory holds
the runs of one user (in its `runs` directory, which holds nothing else), so they can be listed
without looking through the temporary directory, and it must be private to that user (`tj` refuses a
directory of that name that is a link, belongs to someone else or is open to others). The run
directory is removed when the run ends. `tj build --keep` leaves it, for looking at what a command
saw and left, and prints where it is and the command that removes it (`rm -rf
'<temp>/tj-<uid>/runs/<random>' '<temp>/tj-<uid>/runs/<random>.json'`).

A build also cleans up after runs that did not. Every run has a marker next to its directory,
`<temp>/tj-<uid>/runs/<random>.json` (`format`, the process id, the machine, whether the run was
kept and when it started), made before the directory and removed after it, so a cleanup that stops
half way through a directory is finished by the next one. Everything in `runs` is `tj`'s, so every
`.json` file there is the marker of a run. At the end of every build that is not cancelled (a
cancelled one leaves it to the next), `tj` removes the runs of the same user whose process is gone
(it was killed or crashed before it could remove its own), the directory and then the marker, and
says how many on one line. Everything else is left alone: runs kept with `--keep` (you remove those,
with the command `tj` printed), runs whose process is still alive, runs made on another machine or
container (a process id means nothing here), runs whose marker has a format this version does not
know (the only one so far is `run/v1`), and a directory without a marker.

`tj resolve :app` builds the target like `tj build :app` does and prints one line on standard
output: the key of its outputs, `d:040000:<sha256>`. The output of the commands goes to standard
error, so a program can read the key from standard output. The key is made from the files the target
produced and their paths as they are in `tj-out/app`: the same bytes at the same paths give the same key, whatever
the name of the target, the order its outputs were declared in or the permission bits other than the
owner's execute bit (a file is a plain file or an executable, as in git). A target without outputs
has the key of the empty fileset. Every build makes this key: it is made from the copy of the
outputs that the run collects before it moves them into `tj-out`, so it is the key of exactly what
this run produced, whatever another `tj` or a person does to `tj-out/app` (it does not read it). A directory with no files in it is not part of a fileset, as in git: it is not copied into a
worktree and it is not in the outputs, so what a command sees is what the key says. A file name that
a manifest cannot hold (a backslash, or text that is not valid UTF-8) makes the target fail. Symlinks
are not supported yet.

`tj resolve :app:/bin/app` prints the key of one file of the outputs instead, the path being the one
in `tj-out/app`: `d:100644:<sha256>` for a plain file and `d:100755:<sha256>` for an executable one
(the key of the bytes, as in the manifest of the outputs). A path that is not a file of the outputs
is an error (exit code 1, after the target ran). `tj build` takes only whole targets.

## Cache

`tj` keeps the content of the outputs of every target it runs in a cache directory, `tijolo-build`
in the cache directory of the user (`$XDG_CACHE_HOME`, or `~/.cache`, on Linux). Each file of the
outputs is a blob named by the sha256 of its bytes and its mode (`blobs/<ab>/<hex>-<mode>`), and the
manifest of the outputs, which lists the files and their keys, is a blob too, so the key printed by
`tj resolve` is the key of that manifest. A file already in the cache is kept as it is. After a
target succeeds and its outputs are in the cache, `tj` also records the action under the key of the
action (a sha256 of the kind of the target, its command, the paths it produces, the whole
environment the command sees, and the files that were in its worktree when it started), in
`actions/`, as the key of the manifest of its outputs. An exec target whose action is in the cache
is not run again: the files of its outputs are put back in `tj-out/<target>` (the old outputs are
replaced) and its key is the same as when it ran. If a file of the outputs is no longer in the
cache, the target runs. The worktree of the target is still made first, because the key of the
action comes from its files. A file copied into a worktree or into `tj-out` is 0755 if its owner can
execute it and 0644 otherwise, whether it came from a run or from the cache. Nothing is ever removed
from the cache yet. The environment is part of the key as the command sees it (the `env` list
resolved), so a variable of `tj` that is not listed (a session id, say) changes nothing. The key of
an action is always made, so a target that has an input file whose path a fileset cannot hold (a backslash, or bytes that are
not UTF-8 in the name) fails, as one with such an output does. The cache directory must be on a
local file system (Windows and network file systems such as NFS are not supported yet). Without a
home directory (and without `XDG_CACHE_HOME`) `tj` says so and does not run: it needs a cache. If the
cache cannot be written, the target fails. `tj build --no-cache` runs every target without the actions the cache remembers: it does not
look for the action and does not record it, but the outputs are still stored. The outputs are put in
`tj-out` as always.

`tj build --check-determinism` also runs every target, and compares its outputs with what the cache
remembers for the same action (the same command, environment and inputs). Outputs that are the same
print `tj: target t: same outputs as the last time this action ran`. Outputs that differ fail the
target, and the message names the files that differ when the earlier outputs are still in the
store: either the target is not deterministic, or it reads something that is not in its action (the
time, the network, a variable of the environment). An action with no record has nothing to compare,
and `tj` says so; the check never records anything, so run a normal build first to make the record.
It does not go with `--no-cache`. The first target that differs stops the build, as any failure does.

`tj list` prints a line for each target, in the order a full build runs them: `:name`, its kind,
the targets it uses and the paths it produces. It reads the file and runs nothing.
