from langchain_core.runnables.config import set_config_context


def relay(config, source):
    # context.run is contextvars' Context.run: it steps a plain iterator, and
    # StopIteration ends the loop when the source is exhausted.
    with set_config_context(config) as context:
        while True:
            item = context.run(next, source)
            yield item
