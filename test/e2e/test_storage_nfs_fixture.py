"""Cleanup classifiers must distinguish absence from an unavailable daemon."""
import subprocess
import unittest

from storage_nfs_fixture import absent_container


class ContainerAbsenceTests(unittest.TestCase):
    def test_only_explicit_absence_counts_as_removed(self):
        for stderr, expected in (
            ('Error response from daemon: No such container: owned', True),
            ('error: NO SUCH CONTAINER: owned', True),
            ('Cannot connect to the Docker daemon', False),
            ('permission denied', False),
            ('context deadline exceeded', False),
            ('', False),
        ):
            with self.subTest(stderr=stderr):
                result = subprocess.CompletedProcess([], 1, '', stderr)
                self.assertEqual(absent_container(result), expected)

    def test_successful_query_cannot_prove_absence(self):
        self.assertFalse(absent_container(subprocess.CompletedProcess([], 0, '[]', 'No such container')))


if __name__ == '__main__':
    unittest.main()
