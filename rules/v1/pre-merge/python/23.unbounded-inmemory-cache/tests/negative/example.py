from functools import cache, lru_cache


@cache
def settings():
    return load_settings()


@lru_cache(maxsize=1024)
def render(template, context_key):
    return compile_template(template, context_key)


import functools
from pathlib import Path

_PROMPTS = Path(__file__).parent / "prompts"


@functools.cache
def load_prompt(filename):
    # Keyed by the few prompt files shipped beside this module.
    return (_PROMPTS / filename).read_text("utf-8")


@cache
def builtin_doc(doc_id):
    # Called only from start-up code, never with request data: the
    # argument space is the program's own fixed set of documents.
    return DOCS[doc_id]
