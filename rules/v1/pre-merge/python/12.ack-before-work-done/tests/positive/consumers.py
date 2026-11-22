from confluent_kafka import Consumer
from kafka import KafkaConsumer

orders = KafkaConsumer("orders", bootstrap_servers="localhost:9092", group_id="billing")  # expect-finding
payments = Consumer({"bootstrap.servers": "localhost:9092", "group.id": "billing"})  # expect-finding
