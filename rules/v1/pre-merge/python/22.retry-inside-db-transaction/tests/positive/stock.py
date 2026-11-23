import time

from django.db import IntegrityError, transaction


def reserve(items):
    with transaction.atomic():
        for attempt in range(3):  # expect-finding
            try:
                Reservation.objects.create(items=items)
                break
            except IntegrityError:
                time.sleep(0.1)
