"""Tests for version 2 witness coverage. No Docker or network."""
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent / 'upgrade'))
from upgrade import Refuse, matched_witness

LOCAL = '10000000-0000-4000-8000-000000000001'
ONLINE = '10000000-0000-4000-8000-000000000002'


class OnlineWitness(unittest.TestCase):
    def test_empty_owned_shelf(self):
        self.assertEqual({}, matched_witness([], {'counts': {'local': 0, 'online': 0}, 'books': []}))

    def test_no_fake_empty_or_cross_owner(self):
        for items in ([], [{'id': ONLINE, 'kind': 'online'}]):
            with self.subTest(items=items), self.assertRaises(Refuse):
                matched_witness(items, {'counts': {'local': 1, 'online': 0}, 'books': []})

    def test_online_and_local_cannot_be_interchanged(self):
        for kind in ('local', 'unknown'):
            with self.subTest(kind=kind), self.assertRaises(Refuse):
                matched_witness([{'id': ONLINE, 'kind': kind}], {
                    'counts': {'local': 0, 'online': 1}, 'books': [{'id': ONLINE, 'kind': 'online'}]})

    def test_mixed_collection_requires_both_kinds(self):
        rows = [{'id': LOCAL, 'kind': 'local'}, {'id': ONLINE, 'kind': 'online'}]
        self.assertEqual({LOCAL, ONLINE}, set(matched_witness(rows, {
            'counts': {'local': 1, 'online': 1}, 'books': rows})))
        self.assertRaises(Refuse, matched_witness, rows[:1], {
            'counts': {'local': 1, 'online': 1}, 'books': rows[:1]})


if __name__ == '__main__':
    unittest.main()
