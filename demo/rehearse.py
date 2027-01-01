#!/usr/bin/env python3
"""Rehearses an incident on a virtax worker, and has Warmscene look into it. It takes about four minutes.

    asroot python3 demo/rehearse.py FOLDER     runs it all, and leaves the evidence and a drawing of it in FOLDER
    asroot python3 demo/rehearse.py --remove   removes the machine, its points, its disks and its network

where asroot is this, because sudo alone keeps neither the cluster's address and key nor the place vx is in:

    asroot() { sudo --preserve-env=VIRTAX_API,VIRTAX_API_KEY env "PATH=$PATH" "$@"; }

It needs a cluster of virtax 0.1.24, its vx, ./warmscene, and demo/check. The shop has a hole in it and no public port: keep it that way.
"""
import base64, http.client, json, os, re, shlex, shutil, subprocess, sys, threading, time, urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
WARMSCENE = os.path.join(os.path.dirname(HERE), "warmscene")
CHECK = os.path.join(HERE, "check")
NAME = "warmscene-demo"


def vx(*args):
    """Runs vx and gives its answer. Its conflicts, when two things happen at once, are asked again."""
    at = args.index("--") if "--" in args else len(args)
    for _ in range(100):
        r = subprocess.run(["vx", *args[:at], "--json", *args[at:]], capture_output=True, text=True)
        answer = json.loads(r.stdout or r.stderr or "{}")
        if answer.get("failure") != "conflict":
            break
        time.sleep(0.1)
    if "failure" in answer or r.returncode:
        sys.exit(f"vx {' '.join(args[:2])}: {answer.get('reason') or r.stderr or r.stdout}")
    return answer


def say(text):
    print(f"\n\033[1m{text}\033[0m", flush=True)


def warmscene(command, *args):
    """Runs warmscene, and shows the command. The cluster's IDs are cut short in both, so that anyone may see them."""
    args = [command, "--hide-ids", *args]
    print("$ warmscene", re.sub(r"([a-z]{3})_[0-9a-f]{16,}", r"\1_…", shlex.join(args)), flush=True)
    subprocess.run([WARMSCENE, *args], check=True)


def supported():
    """Stops before anything is made, if Warmscene could not seal what this makes. The check is the one of "warmscene seal",
    which needs a machine to be asked."""
    if not os.path.exists(CHECK):
        sys.exit("There is no demo/check yet: CGO_ENABLED=0 go build -trimpath -o demo/check ./demo")
    if subprocess.run([CHECK]).returncode:
        sys.exit("Nothing was made.")


def remove():
    ours = [m for m in vx("machine", "list")["machines"] if m["name"].startswith(NAME)]
    for p in vx("point", "list")["points"]:
        if p["of"] in [m["id"] for m in ours]:
            vx("point", "remove", p["id"])
    for m in ours:
        subprocess.run(["vx", "machine", "stop", m["id"], "--force", "--wait"], capture_output=True)
        vx("machine", "remove", m["id"])
    for kind in "disk", "network":
        for x in vx(kind, "list")[kind + "s"]:
            if x["name"].startswith(NAME):
                vx(kind, "remove", x["id"])


def shop():
    """Makes the machine: an image of Python with ps, ss and an init added, the shop, and a disk for its data."""
    network = vx("network", "create", "--name", NAME)["id"]
    boot = vx("disk", "from-image", "docker.io/library/python:3.13-slim", "--name", NAME + "-boot")["id"]
    data = vx("disk", "create", "1G", "--name", NAME + "-data")["id"]
    vx("disk", "wait", boot), vx("disk", "wait", data)
    build = vx("machine", "create", boot, "--name", NAME + "-build", "--net", f"eth0={network}", "--wait", "--", "sleep", "infinity")["id"]
    inside = ["vx", "machine", "exec", "--no-terminal", build, "--", "sh", "-c"]
    subprocess.run(inside + ["mkdir -p /app; apt-get -qq update && apt-get -qq install -y procps iproute2 tini"], check=True, capture_output=True)
    subprocess.run(["vx", "machine", "fs", "write", build, "/app/shop.py", "--input", HERE + "/shop.py"], check=True, capture_output=True)
    subprocess.run(inside + ["sync"], check=True)
    vx("machine", "stop", build, "--wait"), vx("machine", "remove", build)
    machine = vx("machine", "create", boot, "--name", NAME, "--cpus", "2", "--memory", "512M", "--net", f"eth0={network}",
                 "--block", f"data={data}:/srv", "--wait", "--", "tini", "--", "python3", "/app/shop.py")["id"]
    nets = [d for d in vx("machine", "get", machine)["shape"]["devices"] if d["kind"] == "net"]
    return machine, nets[0]["address"]


def ask(address, method, path):
    c = http.client.HTTPConnection(address, 8000, timeout=60)
    c.request(method, path, body=b"" if method == "POST" else None)
    return c.getresponse().read().decode()


def through_the_hole(address, command):
    return ask(address, "GET", "/thumb?name=" + urllib.parse.quote("mug.txt; " + command))


def customers(address):
    while True:
        try:
            ask(address, "POST", "/order")
        except (OSError, http.client.HTTPException):
            return
        time.sleep(0.02)


def routine(machine, n):
    point = vx("machine", "capture", machine, "--name", f"{NAME}-routine-{n}")["id"]
    vx("point", "wait", point)
    return point


def main(folder):
    if os.path.exists(folder):
        sys.exit(f"{folder} is there already")
    supported()
    say("A shop opens, and customers order")
    machine, address = shop()
    while True:
        try:
            ask(address, "GET", "/health")
            break
        except OSError:
            time.sleep(0.5)
    threading.Thread(target=customers, args=[address], daemon=True).start()
    time.sleep(60)
    say("Two points are captured as a matter of routine")
    points = [routine(machine, 1)]
    time.sleep(30)
    points.append(routine(machine, 2))
    time.sleep(10)

    say("Someone comes in through a hole in the shop")
    code = base64.b64encode(open(HERE + "/intruder.py", "rb").read()).decode()
    through_the_hole(address, f"echo {code} | base64 -d > /dev/shm/.X1; python3 /dev/shm/.X1 &")
    time.sleep(20)

    say("Customers complain. Warmscene captures two moments more, and seals all four")
    bye = "import socket; s = socket.create_connection(('127.0.0.1', 4444)); s.sendall(b'leave'); s.recv(9)"
    leaves = threading.Timer(8, through_the_hole, [address, f'(sleep 2; python3 -c "{bye}") > /dev/null 2>&1 &'])
    leaves.start()  # between the two captures, the intruder takes every trace away and goes
    os.mkdir(folder, 0o700)
    evidence = folder + "/evidence"
    warmscene("seal", "--with", ",".join(points), "--points", "2", "--why", "Customers see a strange payout account", machine, evidence)

    say("What anyone sees who logs in now: nothing")
    look = "ps axo pid,ppid,args; ss -lnt; ls -A /dev/shm /srv/shop/static; cat /srv/shop/config.json; echo"
    subprocess.run(["vx", "machine", "exec", "--no-terminal", machine, "--", "sh", "-c", look])
    say("What Warmscene sees: they came")
    warmscene("diff", "--in", evidence, "--quiet", "P0,P1", "P1", "P2")
    say("and they went")
    warmscene("diff", "--in", evidence, "--quiet", "P0,P1", "P2", "P3")
    say("Back in the moment when they were there")
    who = "import socket; s = socket.create_connection(('127.0.0.1', 4444)); s.sendall(b'who'); print(s.recv(999).decode())"
    warmscene("open", "--in", evidence, "P2", "--", "sh", "-c", f'ps axo pid,ppid,args; ss -lntp; python3 -c "{who}"')
    warmscene("report", "--quiet", "P0,P1", evidence, folder + "/report.html")
    say(f"Now open {folder}/report.html in a browser")
    print(f"Only root can read it here. To take a copy: sudo cat {shlex.quote(folder)}/report.html > report.html")


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    if os.geteuid() or not shutil.which("vx"):
        sys.exit("This has to run as root, with vx on the PATH and the cluster's address and key in the environment:\n\n"
                 "    sudo --preserve-env=VIRTAX_API,VIRTAX_API_KEY env \"PATH=$PATH\" python3 demo/rehearse.py " + shlex.quote(sys.argv[1]))
    if not os.path.exists(WARMSCENE):
        sys.exit("There is no ./warmscene yet: CGO_ENABLED=0 go build -trimpath -o warmscene ./cmd/warmscene")
    remove() if sys.argv[1] == "--remove" else main(sys.argv[1])
