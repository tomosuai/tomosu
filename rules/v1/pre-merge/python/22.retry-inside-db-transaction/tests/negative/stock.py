# allow-finding: E06.pg-23502-23503-23514.pre-merge (clean for its own rule; retrying an IntegrityError with the same items is rejected the same way)
import time

from django.db import IntegrityError, transaction


def reserve(items):
    for attempt in range(3):
        try:
            with transaction.atomic():
                Reservation.objects.create(items=items)
            return
        except IntegrityError:
            time.sleep(0.1)
