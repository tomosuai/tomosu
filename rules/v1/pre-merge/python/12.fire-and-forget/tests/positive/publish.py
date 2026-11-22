from confluent_kafka import Producer
from kafka import KafkaProducer


def publish_order(order):
    producer = KafkaProducer(bootstrap_servers="localhost:9092")
    producer.send("orders", order)  # expect-finding


def publish_payment(payment):
    producer = Producer({"bootstrap.servers": "localhost:9092"})
    producer.produce("payments", payment)  # expect-finding
    producer.flush()
