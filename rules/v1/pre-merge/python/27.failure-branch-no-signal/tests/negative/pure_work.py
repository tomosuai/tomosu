"""Handlers around work that never leaves the process are not flagged."""


def collect_weights(rows):
    weights = {}
    for name, raw in rows:
        try:
            weights.setdefault(name, []).append(float(raw))
        except Exception:
            pass
    return weights


class Panel:
    def show_footer(self):
        try:
            self.find_widget("#footer").visible = True
        except Exception:
            pass


class Wrapper:
    def __del__(self):
        try:
            self.release_everything_now()
        except Exception:
            pass


def reset_all(pools):
    for pool in pools:
        try:
            pool.force_close_all()
        except Exception:
            pass


def looks_like_link(text):
    is_link = False
    try:
        import urllib.parse

        parts = urllib.parse.urlsplit(text)
        is_link = parts.scheme.lower().startswith("http")
    except Exception:
        pass
    return is_link


def show_in_browser(link):
    import webbrowser

    try:
        shown = webbrowser.open(link)
    except Exception:
        shown = False
    return shown
