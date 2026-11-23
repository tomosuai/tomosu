import boto3

s3 = boto3.client("s3")


def all_keys(bucket):  # expect-finding
    return [o["Key"] for o in s3.list_objects_v2(Bucket=bucket).get("Contents", [])]
