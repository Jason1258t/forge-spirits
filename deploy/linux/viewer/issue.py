"""Save a random operator credential locally. Only the digest goes to the home service."""
import hashlib
import os
from pathlib import Path
import secrets
import sys

password = secrets.token_urlsafe(32)
os.umask(0o077)
with Path(sys.argv[1]).open("x") as f:
    f.write(f"operator:{password}\n")
print(hashlib.sha256(password.encode()).hexdigest())
