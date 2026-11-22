from functools import lru_cache
from importlib.metadata import entry_points


@lru_cache(maxsize=None)
def extension_names(namespace):
    # A handful of namespaces, fixed for the life of the process.
    return [(ep.name, ep.value) for ep in entry_points(group=namespace)]
