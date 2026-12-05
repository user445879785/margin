# Margin's warm yt-dlp (ytzyg.go writes this file into Alpine and starts it).
#
# Starting yt-dlp costs the Atom many seconds: Python starts, then imports yt-dlp's hundreds
# of modules out of its zip file, compiling each one again every time (a zip can't keep .pyc
# files). This process imports yt-dlp once, from an unpacked copy, and waits. For each run
# Margin connects to the socket and sends the arguments with its stdout and stderr pipes
# (SCM_RIGHTS); a forked child, which already has yt-dlp in memory, runs yt_dlp.main() on those
# pipes. The exit code goes back on the socket. If Margin hangs up first, the run is killed.
#
#   python3 ytzyg.py <unpacked yt-dlp dir> <socket path>

import array
import json
import os
import select
import signal
import socket
import sys

libdir, sockpath = sys.argv[1], sys.argv[2]
sys.path.insert(0, libdir)
sys.argv = ["yt-dlp"]

import yt_dlp  # noqa: E402  the point of this process

try:  # the parts every YouTube run needs, loaded now rather than in each child
    import yt_dlp.extractor  # noqa: F401
    import yt_dlp.extractor.youtube  # noqa: F401
except Exception:
    pass

# Everything a run sets up before it reaches YouTube (network handlers, postprocessors, the
# extractor list: ~1.5 s of each run on the Atom, bridge 0028), done once here.
try:
    with yt_dlp.YoutubeDL({"quiet": True, "no_warnings": True}) as _y:
        _y.get_info_extractor("Youtube")
except Exception:
    pass

# Keep YouTube's player, already taken apart by the puzzle solver, in the cache between runs.
# yt-dlp has this but ships it off ("files are large and we do not support rotation"): without
# it Node parses the whole ~2.5 MB player for every video (~9 s of the Atom's 18-23 s, bridge
# 0026). Margin removes old copies itself (ytzygPrune).
try:
    from yt_dlp.extractor.youtube.jsc._builtin import ejs as _ejs

    _ejs.EJSBaseJCP._ENABLE_PREPROCESSED_PLAYER_CACHE = True
    print("# player cache on", flush=True)
except Exception as e:  # an older or newer yt-dlp: it still works, only slower
    print("# player cache off: %s" % e, flush=True)


def recv_request(conn):
    fds = array.array("i")
    msg, anc, _flags, _addr = conn.recvmsg(1 << 20, socket.CMSG_SPACE(4 * fds.itemsize))
    for level, kind, data in anc:
        if level == socket.SOL_SOCKET and kind == socket.SCM_RIGHTS:
            fds.frombytes(data[: len(data) - (len(data) % fds.itemsize)])
    # The rest of a long request (arguments rarely pass 1 MB, but read to the newline).
    while not msg.endswith(b"\n"):
        more = conn.recv(1 << 20)
        if not more:
            break
        msg += more
    return json.loads(msg), list(fds)


def run(args, out, err):
    os.setsid()
    devnull = os.open(os.devnull, os.O_RDONLY)
    os.dup2(devnull, 0)
    os.dup2(out, 1)
    os.dup2(err, 2)
    code = 0
    try:
        yt_dlp.main(args)
    except SystemExit as e:
        if isinstance(e.code, int):
            code = e.code
        elif e.code is not None:
            sys.stderr.write(str(e.code) + "\n")
            code = 1
    except BaseException as e:  # noqa: BLE001  report anything, never return to the loop
        sys.stderr.write("ERROR: %s\n" % e)
        code = 1
    try:
        sys.stdout.flush()
        sys.stderr.flush()
    except Exception:
        pass
    os._exit(code & 0xFF)


def serve(conn):
    """One connection, in its own forked process: start the run, watch the socket, report."""
    try:
        req, fds = recv_request(conn)
    except Exception:
        os._exit(0)
    if len(fds) < 2:
        os._exit(0)
    pid = os.fork()
    if pid == 0:
        conn.close()
        if req.get("cwd"):
            try:
                os.chdir(req["cwd"])
            except OSError:
                pass
        for k, v in (req.get("env") or {}).items():
            os.environ[k] = v
        run(req.get("args") or [], fds[0], fds[1])
    for fd in fds:
        os.close(fd)
    code = None
    while code is None:
        r, _, _ = select.select([conn], [], [], 0.2)
        if r:  # Margin hung up (or wrote): the run isn't wanted any more
            try:
                gone = conn.recv(1) == b""
            except OSError:
                gone = True
            if gone:
                try:
                    os.killpg(pid, signal.SIGKILL)
                except OSError:
                    pass
        p, status = os.waitpid(pid, os.WNOHANG)
        if p == pid:
            code = os.waitstatus_to_exitcode(status) if hasattr(os, "waitstatus_to_exitcode") else status >> 8
    try:
        conn.sendall(("%d\n" % code).encode())
    except OSError:
        pass
    os._exit(0)


def main():
    try:
        os.unlink(sockpath)
    except OSError:
        pass
    srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    srv.bind(sockpath)
    os.chmod(sockpath, 0o600)
    srv.listen(16)
    signal.signal(signal.SIGCHLD, signal.SIG_IGN)  # the servers below are never waited for
    print("ready", flush=True)
    while True:
        conn, _ = srv.accept()
        if os.fork() == 0:
            signal.signal(signal.SIGCHLD, signal.SIG_DFL)
            srv.close()
            serve(conn)
        conn.close()


main()
