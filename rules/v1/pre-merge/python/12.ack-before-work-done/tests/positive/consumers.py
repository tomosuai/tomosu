from confluent_kafka import Consumer, DeserializingConsumer
from kafka import KafkaConsumer


def bill_orders():
    orders = KafkaConsumer("orders", bootstrap_servers="localhost:9092", group_id="billing")
    for record in orders:  # expect-finding
        charge(record.value)


def settle_payments():
    payments = Consumer({"bootstrap.servers": "localhost:9092", "group.id": "billing"})
    payments.subscribe(["payments"])
    while True:  # expect-finding
        msg = payments.poll(1.0)
        if msg is not None:
            charge(msg.value())


def ship_parcels(value_deserializer):
    settings = {
        "bootstrap.servers": "localhost:9092",
        "group.id": "shipping",
        "value.deserializer": value_deserializer,
    }
    parcels = DeserializingConsumer(settings)
    parcels.subscribe(["parcels"])
    while True:  # expect-finding
        for msg in parcels.consume(num_messages=50, timeout=1.0):
            charge(msg.value())


def charge(value):
    pass
