from functools import cache, lru_cache


@cache
def settings():
    return load_settings()


@lru_cache(maxsize=1024)
def render(template, context_key):
    return compile_template(template, context_key)
