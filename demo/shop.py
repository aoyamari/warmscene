"""A small web shop, for a rehearsed incident. It takes orders over HTTP and keeps them in SQLite.

It has a hole on purpose: /thumb hands the name of a picture to a shell. Never run it where others can reach it.
"""
import json, os, random, sqlite3, subprocess, sys, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

HOME = "/srv/shop"
DB, CONFIG, LOG = HOME + "/orders.db", HOME + "/config.json", HOME + "/access.log"


def connect():
    db = sqlite3.connect(DB, timeout=30)
    db.execute("pragma journal_mode=wal")
    return db


def prepare():
    os.makedirs(HOME + "/static", exist_ok=True)
    if os.path.exists(DB):
        return
    with open(CONFIG, "w") as f:
        json.dump({"currency": "EUR", "payout": "acct_shop_main"}, f)
    with open(HOME + "/static/mug.txt", "w") as f:
        f.write("a picture of a mug\n")
    db, r = connect(), random.Random(7)
    first, last = "Ada Ben Cleo Dan Eva Finn Gia Hugo Ida Jon".split(), "Reed Moss Hale Lane Marsh Stone Wells York".split()
    with db:
        db.execute("create table customers(id integer primary key, name, email, card)")
        db.execute("create table orders(id integer primary key, at, customer, item, payout)")
        db.executemany("insert into customers(name, email, card) values(?, ?, ?)", (
            (f"{r.choice(first)} {r.choice(last)}", f"customer{i}@example.com", f"card_{r.getrandbits(96):024x}") for i in range(20000)))


def bookkeeper():
    """A second process, as a shop has: every few seconds it adds up the orders."""
    db = connect()
    with open(HOME + "/totals.csv", "a", buffering=1) as out:
        while True:
            time.sleep(3)
            out.write("%d,%d\n" % (time.time(), db.execute("select count(*) from orders").fetchone()[0]))


class Shop(BaseHTTPRequestHandler):
    log = lock = db = None

    def do_GET(self):
        url = urlsplit(self.path)
        if url.path == "/thumb":
            name = parse_qs(url.query).get("name", [""])[0]
            # The hole: whatever comes after a semicolon in the name is run.
            self.answer(subprocess.run(f"ls -l {HOME}/static/{name}", shell=True, capture_output=True, text=True).stdout)
        elif url.path == "/health":
            with self.lock:
                n = self.db.execute("select count(*) from orders").fetchone()[0]
            self.answer(json.dumps({"pid": os.getpid(), "orders": n, "boot": open("/proc/sys/kernel/random/boot_id").read().strip()}))
        else:
            self.answer("mugs, 12 EUR each\n")

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        payout = json.load(open(CONFIG))["payout"]
        with self.lock, self.db:
            n = self.db.execute("insert into orders(at, customer, item, payout) values(?, ?, 'mug', ?)", (time.time(), random.randrange(20000), payout)).lastrowid
        self.answer(f"order {n}\n")

    def answer(self, text):
        self.send_response(200)
        self.send_header("Content-Length", str(len(text.encode())))
        self.end_headers()
        self.wfile.write(text.encode())

    def log_message(self, form, *args):
        with open(LOG, "a") as f:
            f.write("%s %s\n" % (time.strftime("%H:%M:%S"), form % args))


if __name__ == "__main__":
    if sys.argv[1:] == ["bookkeeper"]:
        bookkeeper()
    prepare()
    subprocess.Popen([sys.executable, __file__, "bookkeeper"])
    Shop.lock, Shop.db = threading.Lock(), sqlite3.connect(DB, check_same_thread=False, timeout=30)
    print("the shop is open", flush=True)
    ThreadingHTTPServer(("0.0.0.0", 8000), Shop).serve_forever()
