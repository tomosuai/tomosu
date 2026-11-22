from confluent_kafka import Consumer
from kafka import KafkaConsumer

orders = KafkaConsumer("orders", bootstrap_servers="localhost:9092", group_id="billing", enable_auto_commit=False)
payments = Consumer({"bootstrap.servers": "localhost:9092", "group.id": "billing", "enable.auto.commit": False})
