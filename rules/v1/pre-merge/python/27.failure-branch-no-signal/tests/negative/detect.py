import json
import subprocess


def package_manager(path):
    # None is the answer when it cannot be told: the caller handles it.
    try:
        with open(path) as f:
            return json.load(f).get("packageManager")
    except Exception:
        return None


def docker_buildx():
    try:
        subprocess.run(["docker", "buildx", "version"], check=True, capture_output=True)
        return True, None
    except Exception:
        return False, "Unable to verify local Docker build support."
