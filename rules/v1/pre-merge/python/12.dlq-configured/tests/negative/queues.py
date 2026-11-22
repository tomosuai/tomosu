import pika

connection = pika.BlockingConnection(pika.ConnectionParameters("localhost"))
channel = connection.channel()
channel.queue_declare(queue="orders", durable=True, arguments={"x-dead-letter-exchange": "orders.dlx"})
channel.queue_declare(queue="", exclusive=True)
