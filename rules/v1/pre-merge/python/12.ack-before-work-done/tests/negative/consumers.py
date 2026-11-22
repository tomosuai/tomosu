from confluent_kafka import Consumer, TopicPartition
from kafka import KafkaConsumer


def bill_orders():
    orders = KafkaConsumer("orders", bootstrap_servers="localhost:9092", group_id="billing", enable_auto_commit=False)
    for record in orders:
        charge(record.value)
        orders.commit()


def settle_payments():
    payments = Consumer({"bootstrap.servers": "localhost:9092", "group.id": "billing", "enable.auto.commit": False})
    payments.subscribe(["payments"])
    while True:
        msg = payments.poll(1.0)
        if msg is not None:
            charge(msg.value())
            payments.commit(message=msg, asynchronous=False)


def backlog(topic, partitions):
    # Built only to read offsets: nothing is consumed, so nothing is auto-committed.
    probe = Consumer({"bootstrap.servers": "localhost:9092", "group.id": "lag-probe"})
    total = 0
    for partition in partitions:
        low, high = probe.get_watermark_offsets(TopicPartition(topic, partition))
        total += high - low
    probe.close()
    return total


def drain(config):
    # The config comes from the caller and may disable auto-commit; it is not visible here.
    events = Consumer(config)
    events.subscribe(["events"])
    while True:
        msg = events.poll(1.0)
        if msg is not None:
            charge(msg.value())


def replay():
    # No group: kafka-python never commits offsets for a consumer without a group_id.
    audit = KafkaConsumer("audit", bootstrap_servers="localhost:9092", auto_offset_reset="earliest")
    for record in audit:
        charge(record.value)


def charge(value):
    pass
