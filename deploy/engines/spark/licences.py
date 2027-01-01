"""Fails if a Python package in Spark's image has a licence that CLEAN_ROOM.md doesn't
allow in what DataWell ships. check.sh runs it in the container."""

import importlib.metadata
import re

ALLOWED = {
    "0BSD", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "CC0-1.0", "ISC", "MIT", "PSF-2.0", "Zlib",
}
# These don't state it in the way that programs read. A person looked at their licence files.
LOOKED_AT = {"pandas": "BSD-3-Clause", "protobuf": "BSD-3-Clause", "pytz": "MIT", "tzdata": "Apache-2.0"}

wrong = False
packages = {p.name.lower(): p for p in importlib.metadata.distributions()}
if len(packages) < 10:
    raise SystemExit("FAILED this doesn't see the packages, so it would prove nothing")
for name, package in sorted(packages.items()):
    said = package.metadata.get("License-Expression") or LOOKED_AT.get(name, "")
    # Every part has to be allowed, also where one could choose.
    parts = [p for p in re.split(r"[\s()]+", said) if p not in ("", "AND", "OR")]
    if not parts or not set(parts) <= ALLOWED:
        wrong = True
        print(f"FAILED {name} has the licence {said or 'that it does not state'!r}")
if wrong:
    raise SystemExit(1)
print(f"ok    the licences of {len(packages)} Python packages in the image are allowed")
