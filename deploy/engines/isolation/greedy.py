"""Uses up what it can: programs, then memory. check.sh first makes sure that there
are limits, and looks at the others meanwhile. It stops a little above them."""

import errno
import os
import sys
import time

print("started", flush=True)
if sys.argv[1] == "programs":
    children = []
    try:
        while len(children) < 1100:
            child = os.fork()
            if child == 0:
                time.sleep(60)
                os._exit(0)
            children.append(child)
        print("got it all")
    except OSError as e:
        print("was refused" if e.errno == errno.EAGAIN else f"something else: {e}", f"after {len(children)}")
    for child in children:
        os.kill(child, 9)
    sys.exit()
taken = []
try:
    for _ in range(3500):
        taken.append(b"x" * (1 << 20))
    print("got it all")
except MemoryError:
    print("was refused")
