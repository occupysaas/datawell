"""Uses up what it can: programs, then memory. check.sh looks at the others meanwhile."""

import os
import sys
import time

if sys.argv[1] == "programs":
    children = []
    try:
        while len(children) < 3000:
            child = os.fork()
            if child == 0:
                time.sleep(60)
                os._exit(0)
            children.append(child)
    except OSError:
        pass
    for child in children:
        os.kill(child, 9)
    print("got it all" if len(children) >= 1100 else f"after {len(children)} programs, the next was refused")
    sys.exit()
taken = []
for _ in range(8192):
    taken.append(b"x" * (1 << 20))
print("got it all")
