# Embedded in the fixed container command. Never executed on the host.
import json, os, sys, tempfile
from pathlib import Path

version = Path("/proc/version").read_text().strip()
gvisor = os.uname().release.endswith("-gvisor") or version.endswith("#1 SMP Sun Jan 10 15:06:54 PST 2016")
if os.getuid() != 65532 or not gvisor:
    sys.exit(78)

job = json.loads(sys.stdin.buffer.readline())
root = Path("/tmp/project")
root.mkdir(mode=0o700)
os.chdir(root)
for name, content in job["files"].items():
    path = root / name
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("xb") as f:
        f.write(content.encode("utf-8"))
with tempfile.TemporaryFile(dir="/tmp") as f:
    f.write(job["stdin"].encode("utf-8"))
    f.seek(0)
    print(job["marker"], flush=True)
    if sys.stdin.buffer.readline() != b"run\n":
        sys.exit(78)
    os.dup2(f.fileno(), 0)

python = "/usr/local/bin/python3"
os.execve(python, [python, "-B", "-S", "-u", str(root / job["entry"])],
          {"HOME": "/tmp", "PATH": "/usr/local/bin:/usr/bin:/bin",
           "LANG": "C.UTF-8", "PYTHONPATH": str(root)})
