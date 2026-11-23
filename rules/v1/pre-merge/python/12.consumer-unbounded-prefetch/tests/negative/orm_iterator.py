from reports.models import Invoice


def export_invoices(connection, writer):
    # .iterator() on a query set is not a queue consumer.
    channel = connection.channel()
    for invoice in Invoice.objects.filter(open=True).iterator():
        writer.write(channel, invoice)
