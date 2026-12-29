DELETE FROM dump_records WHERE json_extract(response_upstream_body_descriptor, '$.type') = 'capture';
