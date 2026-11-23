from datetime import datetime, timezone

BANNER = "worker started at {timestamp}"


def banner():
    # Local time on purpose, for a person reading the console.
    return BANNER.format(timestamp=datetime.now().replace(microsecond=0))


def header():
    return f"# run started {datetime.now().isoformat()}"


class Clock:
    def now(self, utc=True):
        if utc:
            return datetime.now(timezone.utc)
        return datetime.now()
