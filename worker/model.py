import os
from concurrent.futures import ThreadPoolExecutor

import numpy as np
import onnxruntime as ort
from huggingface_hub import hf_hub_download
from tokenizers import Tokenizer

MODEL_REPO = "sentence-transformers/all-MiniLM-L6-v2"
MODEL_REVISION = "1110a243fdf4706b3f48f1d95db1a4f5529b4d41"
VERSION = f"all-MiniLM-L6-v2@{MODEL_REVISION}:fp32-mean-l2-96-v1"
DIMENSIONS = 384


class Encoder:
    def __init__(self):
        tokenizer_path = hf_hub_download(MODEL_REPO, "tokenizer.json", revision=MODEL_REVISION)
        model_path = hf_hub_download(MODEL_REPO, "onnx/model.onnx", revision=MODEL_REVISION)
        self.tokenizer = Tokenizer.from_file(tokenizer_path)
        self.tokenizer.enable_truncation(max_length=96)
        options = ort.SessionOptions()
        options.intra_op_num_threads = int(os.getenv("EMBED_THREADS", "2"))
        options.inter_op_num_threads = 1
        options.add_session_config_entry("session.intra_op.allow_spinning", "0")
        self.session = ort.InferenceSession(model_path, options, providers=["CPUExecutionProvider"])
        self.inputs = {item.name for item in self.session.get_inputs()}

    def encode(self, texts):
        return self._encode_tokens(self.tokenizer.encode_batch(texts))

    def encode_catalog(self, texts, inference_batch, executor=None):
        encoded = self.tokenizer.encode_batch(texts)
        # Group by actual token count. Restore input order before inserting the records.
        order = sorted(range(len(encoded)), key=lambda index: len(encoded[index].ids))
        groups = [order[start:start + inference_batch] for start in range(0, len(order), inference_batch)]
        vectors = np.empty((len(encoded), DIMENSIONS), dtype=np.float32)

        def encode_group(indices):
            return self._encode_tokens([encoded[index] for index in indices])

        results = executor.map(encode_group, groups) if executor else map(encode_group, groups)
        for indices, result in zip(groups, results, strict=True):
            vectors[indices] = result
        return vectors

    def _encode_tokens(self, encoded):
        width = max(len(row.ids) for row in encoded)

        def padded(field):
            result = np.zeros((len(encoded), width), dtype=np.int64)
            for index, row in enumerate(encoded):
                values = getattr(row, field)
                result[index, :len(values)] = values
            return result

        arrays = {
            "input_ids": padded("ids"),
            "attention_mask": padded("attention_mask"),
            "token_type_ids": padded("type_ids"),
        }
        hidden, *_ = self.session.run(None, {name: arrays[name] for name in self.inputs})
        mask = arrays["attention_mask"][:, :, None].astype(np.float32)
        pooled = (hidden * mask).sum(axis=1) / mask.sum(axis=1)
        norms = np.linalg.norm(pooled, axis=1, keepdims=True)
        if pooled.shape != (len(encoded), DIMENSIONS) or not np.isfinite(pooled).all() or np.any(norms <= 0):
            raise ValueError("invalid model embedding")
        return pooled / norms
