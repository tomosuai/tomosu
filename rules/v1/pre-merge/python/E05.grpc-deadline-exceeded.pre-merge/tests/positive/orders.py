import grpc

import orders_pb2
import orders_pb2_grpc

channel = grpc.insecure_channel("orders:50051")
stub = orders_pb2_grpc.OrdersStub(channel)


def get_order(order_id):
    return stub.GetOrder(orders_pb2.GetOrderRequest(id=order_id))  # expect-finding
