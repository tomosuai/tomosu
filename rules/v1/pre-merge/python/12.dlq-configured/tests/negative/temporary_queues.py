import pika


def declare_replies(channel, private):
    # Whether the queue is exclusive is decided by the caller, so it may be a private reply queue.
    channel.queue_declare(queue="replies", exclusive=private)
    channel.queue_declare(queue="events.tail", auto_delete=True)
    channel.queue_declare(queue="billing", passive=True)
