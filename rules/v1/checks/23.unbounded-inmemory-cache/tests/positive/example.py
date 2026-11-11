from functools import cache, lru_cache


@cache
def user_permissions(user_id):  # expect-finding
    return load(user_id)


@lru_cache(maxsize=None)
def render(template, context_key):  # expect-finding
    return compile_template(template, context_key)
