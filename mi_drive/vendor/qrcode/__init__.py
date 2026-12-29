"""Minimal vendored copy of python-qrcode (BSD-3-Clause), matrix generation only."""
from .constants import ERROR_CORRECT_H, ERROR_CORRECT_L, ERROR_CORRECT_M, ERROR_CORRECT_Q
from .main import QRCode

__all__ = ["QRCode", "ERROR_CORRECT_H", "ERROR_CORRECT_L", "ERROR_CORRECT_M", "ERROR_CORRECT_Q"]
